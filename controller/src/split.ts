import { constants } from "node:os";
import { setTimeout as sleep } from "node:timers/promises";
import type { OciMachine, OciPoint, Process } from "virtax";
import { why, type Log } from "./log.ts";
import { label, type Vms } from "./vms.ts";

/** What a step asks for: docs/protocol.md section 2. */
export interface Request {
  readonly id: string;
  readonly pid: number;
  readonly user: string;
  readonly copies: number;
  readonly command: readonly string[];
  readonly cwd: string;
  readonly env: Readonly<Record<string, string>>;
  readonly timeout: number;
  /** Paths and patterns to bring back from each copy, inside `cwd`. */
  readonly files: readonly string[];
}

export type Outcome = "passed" | "failed" | "timed_out" | "cancelled" | "lost";

/** Sends a line to the agent. It fails when the agent is gone. */
export type Send = (message: Readonly<Record<string, unknown>>) => Promise<void>;

/** The runner of a job could not be thawed, so the job is lost. */
export class StillFrozen extends Error {}

const isText = (value: unknown): value is string => typeof value === "string" && !value.includes("\0");
const isCount = (value: unknown): value is number => Number.isInteger(value) && (value as number) >= 1;

/** The request in a line, or what is wrong with it. A job may send anything. */
export function parse(message: Readonly<Record<string, unknown>>): Request | string {
  const { id, pid, user, copies, command, cwd, env, timeout, files = [] } = message;
  if (typeof id !== "string" || !/^[a-z0-9]{1,16}$/.test(id)) return "the id is not usable";
  if (!isCount(pid) || !isText(user) || user === "" || !isText(cwd) || !cwd.startsWith("/")) return "the request is incomplete";
  if (!isCount(copies)) return "the number of copies must be at least 1";
  if (!Array.isArray(command) || command.length === 0 || !command.every(isText) || command[0] === "") return "there is no command to run";
  if (typeof env !== "object" || env === null || !Object.values(env).every(isText)) return "the environment is not usable";
  if (!isCount(timeout)) return "the timeout must be at least 1 second";
  if (!Array.isArray(files) || !files.every(isText)) return "the files are not usable";
  return { id, pid, user, copies, command, cwd, files, env: env as Record<string, string>, timeout };
}

/** Places for copies, given out in the order they are asked for. */
export class Places {
  readonly most: number;
  #free: number;
  readonly #waiting: { count: number; go: () => void }[] = [];

  constructor(most: number) {
    this.most = this.#free = most;
  }

  /** Answers with what gives the places back. */
  async take(count: number, signal: AbortSignal): Promise<() => void> {
    signal.throwIfAborted();
    if (count > this.#free || this.#waiting.length > 0) {
      const { promise, resolve, reject } = Promise.withResolvers<void>();
      const entry = { count, go: resolve };
      const giveUp = () => {
        this.#waiting.splice(this.#waiting.indexOf(entry), 1);
        reject(signal.reason);
        this.#next(); // a smaller one behind it may fit
      };
      this.#waiting.push(entry);
      signal.addEventListener("abort", giveUp, { once: true });
      await promise;
      signal.removeEventListener("abort", giveUp);
    } else this.#free -= count;
    let given = false;
    return () => {
      if (given) return;
      given = true;
      this.#free += count;
      this.#next();
    };
  }

  #next(): void {
    while (this.#waiting[0] && this.#waiting[0].count <= this.#free) {
      const { count, go } = this.#waiting.shift()!;
      this.#free -= count;
      go();
    }
  }
}

export interface SplitLimits {
  /** How many copies may exist at once, those of all jobs together. */
  readonly copies: number;
  /** How long a runner may stand still. GitHub gives the job to nobody else for 10 minutes. */
  readonly frozenMs: number;
  /** The first wait after a thaw that failed; it doubles, seven times. */
  readonly thawAgainMs: number;
}

const outputPiece = 32 * 1024;

/** How long the files of a copy may take. */
const filesWithin = 5 * 60_000;

/** Splits jobs: docs/protocol.md section 3. */
export class Splits {
  readonly #vms: Vms;
  readonly #limits: SplitLimits;
  readonly #log: Log;
  readonly #places: Places;
  readonly #active = new Set<string>();
  readonly #frozen = new Set<Promise<unknown>>();
  #closed = false;

  constructor(vms: Vms, limits: SplitLimits, log: Log) {
    this.#vms = vms;
    this.#limits = limits;
    this.#log = log;
    this.#places = new Places(limits.copies);
  }

  /** The splits whose things a sweep has to leave alone. */
  get active(): ReadonlySet<string> {
    return new Set(this.#active);
  }

  /** Freezes nothing more, and waits until no runner stands still. */
  async close(): Promise<void> {
    this.#closed = true;
    await Promise.allSettled(this.#frozen);
  }

  /** Carries out a split to its end and leaves nothing of it. Fails only with `StillFrozen`. */
  async run(job: string, machine: OciMachine, request: Request, send: Send, signal: AbortSignal): Promise<void> {
    const { id, copies } = request;
    const refuse = (error: string) => {
      this.#log("split.refused", { job, split: id, why: error });
      return send({ type: "refused", id, error }).catch(() => {}); // nobody is there to hear it
    };
    if (copies > this.#places.most) return refuse(`${copies} copies were asked for, and this server allows ${this.#places.most}`);

    let free: () => void;
    try {
      free = await this.#places.take(copies, signal);
    } catch {
      return; // cancelled while it waited
    }
    this.#active.add(id);
    try {
      const start = Date.now();
      const labels = { [label.role]: "copy", [label.job]: job, [label.split]: id };
      let point: OciPoint;
      try {
        if (this.#closed) throw new Error("the controller is stopping");
        const taken = this.#capture(machine, `${job}-${id}`, labels, request, signal);
        this.#frozen.add(taken);
        point = await taken.finally(() => this.#frozen.delete(taken));
      } catch (error) {
        if (error instanceof StillFrozen) throw error;
        return await refuse(signal.aborted ? "it was cancelled" : why(error));
      }
      const frozenMs = Date.now() - start;
      this.#log("split.started", { job, split: id, copies, frozenMs });
      await send({ type: "started", id, ms: frozenMs }).catch(() => {});
      const outcomes = await Promise.all(
        Array.from({ length: copies }, (_, at) => this.#copy({ job, index: at + 1, name: `${job}-${id}-${at + 1}`, point, labels, request, send, signal })),
      );
      const passed = outcomes.every((outcome) => outcome === "passed");
      this.#log("split.done", { job, split: id, outcomes: outcomes.join(","), ms: Date.now() - start });
      await send({ type: "split_done", id, outcome: passed ? "passed" : "failed" }).catch(() => {});
    } finally {
      const start = Date.now();
      await this.#vms.removeSplit(id).then(
        () => this.#log("split.removed", { job, split: id, ms: Date.now() - start }),
        (error) => this.#log("split.not-removed", { job, split: id, why: why(error) }), // the next sweep tries again
      );
      this.#active.delete(id);
      free();
    }
  }

  /** Freezes, takes the point and always thaws. */
  async #capture(machine: OciMachine, name: string, labels: Readonly<Record<string, string>>, request: Request, signal: AbortSignal): Promise<OciPoint> {
    try {
      await this.#vms.freeze(machine, request.pid);
      return await this.#vms.capture(machine, name, labels, AbortSignal.any([signal, AbortSignal.timeout(this.#limits.frozenMs)]));
    } finally {
      await this.#thaw(machine);
    }
  }

  async #thaw(machine: OciMachine): Promise<void> {
    for (let tries = 0; ; tries += 1) {
      try {
        return await this.#vms.thaw(machine);
      } catch (error) {
        this.#log("split.thaw-failed", { job: machine.name, why: why(error) });
        if (tries >= 7) throw new StillFrozen(`its runner could not be thawed: ${why(error)}`);
        await sleep(this.#limits.thawAgainMs * 2 ** tries);
      }
    }
  }

  /** One copy, from its start to its removal. It has exactly one outcome, and never throws. */
  async #copy(all: {
    job: string;
    index: number;
    name: string;
    point: OciPoint;
    labels: Readonly<Record<string, string>>;
    request: Request;
    send: Send;
    signal: AbortSignal;
  }): Promise<Outcome> {
    const { job, index, name, point, labels, request, send, signal } = all;
    const { id } = request;
    const start = Date.now();
    let outcome: Outcome = "lost";
    let code: number | undefined;
    let error: string | undefined;
    let began = false;
    const timedOut = new AbortController();
    let timer: NodeJS.Timeout | undefined;
    try {
      signal.throwIfAborted();
      const copy = await this.#vms.copy(point, name, labels);
      signal.throwIfAborted();
      await this.#vms.clean(copy); // nothing runs in a copy unless this has succeeded
      signal.throwIfAborted();
      const readyMs = Date.now() - start;
      await send({ type: "copy_started", id, copy: index, ms: readyMs });
      this.#log("copy.started", { job, split: id, copy: index, ms: readyMs });
      began = true;
      timer = setTimeout(() => timedOut.abort(), request.timeout * 1000);
      code = await this.#command(copy, all, AbortSignal.any([signal, timedOut.signal]));
      clearTimeout(timer); // it is for the command alone
      if (request.files.length > 0) error = await this.#files(copy, all, AbortSignal.any([signal, AbortSignal.timeout(filesWithin)]));
      signal.throwIfAborted();
      if (code !== 0) outcome = "failed"; // also without its files: the test's own result says more
      else if (error === undefined) outcome = "passed";
    } catch (reason) {
      if (signal.aborted) outcome = "cancelled";
      else if (timedOut.signal.aborted) outcome = "timed_out";
      else error = `${began ? "it stopped answering" : "it could not be made ready"} (${why(reason)})`;
    }
    clearTimeout(timer);
    const ms = Date.now() - start;
    this.#log("copy.done", { job, split: id, copy: index, outcome, code, ms, why: error });
    await send({ type: "copy_done", id, copy: index, outcome, code, ms, error }).catch(() => {});
    await this.#vms.removeCopy(name, id).catch(() => {}); // it is logged, and the end of the split tries again
    return outcome;
  }

  /** Runs the command in the copy and answers with its exit code. */
  async #command(copy: OciMachine, { index, request, send }: { index: number; request: Request; send: Send }, signal: AbortSignal): Promise<number> {
    const { id, copies, user, cwd } = request;
    const command = request.command.map((part) => part.replaceAll("{index}", String(index)).replaceAll("{total}", String(copies)));
    const process = await this.#vms.start(copy, command, { user, cwd, env: { ...request.env, DP_INDEX: String(index), DP_TOTAL: String(copies) } });
    return this.#follow(process, { type: "output", id, copy: index, stream: "out" }, { type: "output", id, copy: index, stream: "err" }, send, signal);
  }

  /** Sends the files that were asked for, as a tar. Answers with what went wrong. */
  async #files(copy: OciMachine, { index, request, send }: { index: number; request: Request; send: Send }, signal: AbortSignal): Promise<string | undefined> {
    const { id, user, cwd, files } = request;
    try {
      const process = await this.#vms.pack(copy, files, { user, cwd });
      const code = await this.#follow(process, { type: "files", id, copy: index }, { type: "output", id, copy: index, stream: "err" }, send, signal);
      return code === 0 ? undefined : "its files could not be sent";
    } catch (reason) {
      return `its files could not be sent (${why(reason)})`;
    }
  }

  /** Passes on what a process writes, each stream in lines like the one given, and answers with its exit code. */
  async #follow(process: Process, output: object, errors: object, send: Send, signal: AbortSignal): Promise<number> {
    const pass = async (stream: AsyncIterable<Uint8Array>, line: object) => {
      for await (const bytes of stream)
        for (let at = 0; at < bytes.length; at += outputPiece) {
          signal.throwIfAborted();
          await send({ ...line, data: Buffer.from(bytes.subarray(at, at + outputPiece)).toString("base64") });
        }
    };
    const work = Promise.all([process.exit, pass(process.output, output), pass(process.errors, errors)]);
    const { promise: stopped, reject } = Promise.withResolvers<never>();
    const stop = () => reject(signal.reason);
    signal.addEventListener("abort", stop, { once: true });
    if (signal.aborted) stop();
    try {
      const [exit] = await Promise.race([work, stopped]);
      if ("code" in exit) return exit.code;
      if ("signal" in exit) return 128 + (constants.signals[`SIG${exit.signal.replace(/^SIG/, "")}` as NodeJS.Signals] ?? 0);
      throw new Error("another controller took the command over");
    } finally {
      signal.removeEventListener("abort", stop);
      work.catch(() => {}); // what is left of it ends with the copy
    }
  }
}
