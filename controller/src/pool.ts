import { randomBytes } from "node:crypto";
import type { OciMachine } from "virtax";
import { Agent } from "./agent.ts";
import type { GitHub, GitHubEvents } from "./listener.ts";
import { why, type Log } from "./log.ts";
import type { Splits } from "./split.ts";
import { TakenOver, type Vms } from "./vms.ts";

export interface Limits {
  /** How many job VMs may exist at once. */
  readonly max: number;
  /** How long a runner nobody needs waits for a job before it is taken away. */
  readonly idleMs: number;
  /** How long a job may run. */
  readonly jobMs: number;
  /** How long a runner may take to end once GitHub says its job is complete. */
  readonly endMs: number;
  /** The first wait after a job VM could not be started; it doubles up to a minute. */
  readonly retryMs: number;
}

/** `leaving`: GitHub was asked to forget the runner. `ending`: the VM is going away. */
type State = "starting" | "idle" | "busy" | "leaving" | "ending";

interface Job {
  readonly name: string;
  state: State;
  since: number;
  end: (reason: string) => void;
  readonly ended: Promise<string>;
  agent?: Agent;
}

/** Keeps as many job VMs as GitHub asks for. One VM runs one job and is removed. */
export class Pool implements GitHubEvents {
  readonly #vms: Vms;
  readonly #splits: Splits;
  readonly #github: GitHub;
  readonly #limits: Limits;
  readonly #log: Log;
  readonly #jobs = new Map<string, Job>();
  readonly #working = new Set<Promise<void>>();
  #assigned = 0;
  #open = false;
  #failures = 0;
  #notBefore = 0;
  #timer: NodeJS.Timeout | undefined;
  readonly #takenOver: () => void;

  constructor(vms: Vms, splits: Splits, github: GitHub, limits: Limits, log: Log, takenOver: () => void = () => {}) {
    this.#takenOver = takenOver;
    this.#vms = vms;
    this.#splits = splits;
    this.#github = github;
    this.#limits = limits;
    this.#log = log;
  }

  get names(): ReadonlySet<string> {
    return new Set(this.#jobs.keys());
  }

  /** Takes up the jobs a controller before this one left running and removes the rest. Call it before the listener starts. */
  async recover(): Promise<void> {
    for (const [name, machine] of await this.#vms.jobs()) {
      const runner = machine.phase === "running" && name !== "" ? await this.#vms.joinRunner(machine) : undefined;
      if (!runner) continue;
      await this.#vms.thaw(machine);
      const job = this.#add(name, (await this.#vms.busy(machine)) ? "busy" : "idle");
      this.#log("job.taken-up", { job: name, state: job.state });
      this.#attend(job, machine);
      this.#track(this.#watch(job, runner.ended));
    }
    // Splits do not go on: their copies go, and the agent tells the step that they are lost.
    const removed = await this.sweep();
    if (removed > 0) this.#log("recover.removed", { things: removed });
  }

  /** Removes what belongs to no job or split of ours. */
  async sweep(): Promise<number> {
    return this.#vms.sweep(() => this.names, () => this.#splits.active);
  }

  open(): void {
    this.#open = true;
    this.#timer = setInterval(() => this.#converge(), Math.min(5000, this.#limits.idleMs));
    this.#converge();
  }

  /** Starts nothing more. Running jobs go on in their VMs, and the next controller takes them up. */
  close(): void {
    this.#open = false;
    clearInterval(this.#timer);
  }

  /** From now on the job can split. */
  #attend(job: Job, machine: OciMachine): void {
    job.agent = new Agent(this.#vms, this.#splits, job.name, machine, this.#log, (reason) => job.end(reason));
  }

  /** Waits until every job there is now has ended and its VM is gone. */
  async settled(): Promise<void> {
    while (this.#working.size > 0) await Promise.all(this.#working);
  }

  demand(assigned: number): void {
    if (assigned !== this.#assigned) this.#log("demand", { assigned, vms: this.#jobs.size });
    this.#assigned = assigned;
    this.#converge();
  }

  started(name: string, info: { repository: string; runId: string; job: string }): void {
    const job = this.#jobs.get(name);
    this.#log("job.started", { job: name, known: job !== undefined, repository: info.repository, run: info.runId });
    if (job && job.state !== "ending") this.#to(job, "busy");
  }

  completed(name: string, result: string): void {
    const job = this.#jobs.get(name);
    this.#log("job.completed", { job: name, result });
    if (!job || job.state === "ending") return;
    // No longer counted. GitHub's new demand comes right after this, and starts the next job's VM.
    this.#to(job, "ending");
    setTimeout(() => job.end("the runner did not end by itself"), this.#limits.endMs).unref();
  }

  #add(name: string, state: State): Job {
    const { promise, resolve } = Promise.withResolvers<string>();
    const job: Job = { name, state, since: Date.now(), ended: promise, end: resolve };
    this.#jobs.set(name, job);
    return job;
  }

  #to(job: Job, state: State): void {
    if (job.state === state) return;
    job.state = state;
    job.since = Date.now();
  }

  #track(work: Promise<void>): void {
    this.#working.add(work);
    void work.finally(() => this.#working.delete(work));
  }

  #converge(): void {
    if (!this.#open) return;
    const now = Date.now();
    const wanted = Math.min(this.#assigned, this.#limits.max);
    const active = [...this.#jobs.values()].filter((job) => job.state !== "ending" && job.state !== "leaving");
    for (const job of active) if (job.state === "busy" && now - job.since > this.#limits.jobMs) job.end("it ran for too long");

    if (now >= this.#notBefore) {
      // After a failure one VM is tried at a time.
      const room = Math.min(wanted - active.length, this.#limits.max - this.#jobs.size, this.#failures > 0 ? 1 : Infinity);
      for (let n = 0; n < room; n += 1) this.#track(this.#run(this.#add(`dp-${randomBytes(6).toString("hex")}`, "starting")));
      if (room > 0 && this.#failures > 0) this.#notBefore = Infinity; // until this try is decided
    }

    const spare = active.length - wanted;
    const idle = active.filter((job) => job.state === "idle" && now - job.since > this.#limits.idleMs);
    for (const job of idle.slice(0, Math.max(0, spare))) this.#track(this.#dismiss(job));
  }

  async #dismiss(job: Job): Promise<void> {
    this.#to(job, "leaving");
    // GitHub decides: it may be giving the runner a job at this moment.
    const gone = await this.#github.removeRunner(job.name).catch(() => false);
    if (gone) job.end("nobody needed it");
    else if (job.state === "leaving") this.#to(job, "idle");
  }

  async #run(job: Job): Promise<void> {
    const start = Date.now();
    let machine: OciMachine | undefined;
    let runner: { ended: Promise<void> };
    try {
      const [forked, jit] = await Promise.allSettled([this.#vms.fork(job.name), this.#github.newRunner(job.name)]);
      if (jit.status === "fulfilled" && forked.status === "rejected") void this.#github.removeRunner(job.name).catch(() => {});
      if (forked.status === "rejected") throw forked.reason;
      if (jit.status === "rejected") throw jit.reason;
      machine = forked.value;
      const forkedMs = Date.now() - start;
      this.#attend(job, machine);
      runner = await this.#vms.startRunner(machine, jit.value);
      if (job.state === "starting") this.#to(job, "idle");
      this.#failures = 0;
      this.#notBefore = 0;
      this.#log("job.runner-started", { job: job.name, forkedMs, ms: Date.now() - start });
    } catch (error) {
      const wait = Math.min(this.#limits.retryMs * 2 ** this.#failures, 60_000);
      this.#failures += 1;
      this.#notBefore = Date.now() + wait;
      this.#log("job.not-started", { job: job.name, why: why(error), againInMs: wait });
      setTimeout(() => this.#converge(), wait + 5).unref(); // a timer may be a little early
      await this.#remove(job);
      return;
    }
    await this.#watch(job, runner.ended);
  }

  async #watch(job: Job, runner: Promise<void>): Promise<void> {
    const reason = await Promise.race([
      runner.then(
        () => "its runner ended",
        (error) => (error instanceof TakenOver ? error : `its runner was lost: ${why(error)}`),
      ),
      job.ended,
    ]);
    if (reason instanceof TakenOver) {
      this.#log("taken-over", { job: job.name });
      this.#jobs.delete(job.name);
      this.close();
      this.#takenOver();
      return;
    }
    this.#log("job.ended", { job: job.name, why: reason });
    // A runner may end before GitHub says so. Its job is not to be served twice; the next demand is exact again.
    if (job.state === "idle" || job.state === "busy") this.#assigned = Math.max(0, this.#assigned - 1);
    await this.#remove(job);
  }

  async #remove(job: Job): Promise<void> {
    this.#to(job, "ending");
    const start = Date.now();
    try {
      await job.agent?.stop(); // first, so that no copy is made while the job's things are removed
      await this.#vms.remove(job.name);
      this.#log("job.removed", { job: job.name, ms: Date.now() - start });
    } catch (error) {
      this.#log("job.not-removed", { job: job.name, why: why(error) }); // the next sweep tries again
    }
    this.#jobs.delete(job.name);
    this.#converge();
  }
}
