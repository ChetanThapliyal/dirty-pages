import { setTimeout as sleep } from "node:timers/promises";
import { failed, type Client, type Disk, type Machine, type Network, type OciMachine, type OciPoint, type Point, type Process } from "virtax";
import { why, type Log } from "./log.ts";

/** The only record of what is ours: docs/protocol.md section 4. */
export const label = { role: "dp.role", job: "dp.job", split: "dp.split", built: "dp.built" } as const;

/** The runner's configuration comes on standard input, so that it is in no command line. */
const runRunner = 'read -r J; export ACTIONS_RUNNER_INPUT_JITCONFIG="$J"; unset J; exec ./run.sh > /tmp/runner.log 2>&1';

/** Another controller works with our VMs. Whoever finds this out stops and touches nothing. */
export class TakenOver extends Error {
  constructor() {
    super("another controller took the runner over");
  }
}

type Labels = Readonly<Record<string, string>>;

/** The part of us in the VM. */
const dp = "/opt/dp/dp";

/** virtax waits without a limit of its own, so each wait gets one. */
const startWithin = 60_000;

async function bothOf<A, B>(first: Promise<A>, second: Promise<B>): Promise<[A, B]> {
  const [one, two] = await Promise.allSettled([first, second]);
  if (one.status === "rejected") throw one.reason;
  if (two.status === "rejected") throw two.reason;
  return [one.value, two.value];
}

/** Everything the controller asks of virtax for a job. */
export class Vms {
  readonly #client: Client;
  readonly #log: Log;

  constructor(client: Client, log: Log) {
    this.#client = client;
    this.#log = log;
  }

  /** The template built last. */
  async template(): Promise<OciPoint> {
    const points = await this.#client.point.list({ labels: { [label.role]: "template" } });
    const usable = points.filter((point): point is OciPoint => point.kind === "oci" && point.ready && !point.failed);
    const newest = usable.sort((a, b) => Number(b.labels?.[label.built] ?? 0) - Number(a.labels?.[label.built] ?? 0))[0];
    if (!newest) throw new Error("there is no template: run scripts/build-template.sh");
    return newest;
  }

  /** A job VM: a fork of the template. */
  async fork(name: string): Promise<OciMachine> {
    return this.#fork(await this.template(), name, { [label.role]: "job", [label.job]: name }, true);
  }

  /** A copy of a job VM. Nothing it sends leaves its network, from its first moment. */
  async copy(point: OciPoint, name: string, labels: Labels): Promise<OciMachine> {
    return this.#fork(point, name, labels, false);
  }

  /** A VM that carries on from a point, on a network of its own: rules for outbound traffic do not cover its neighbours. */
  async #fork(point: OciPoint, name: string, labels: Labels, egress: boolean): Promise<OciMachine> {
    // Both have to be decided before either's failure is told: what is still being made then could not be cleaned up.
    const [network, disk] = await bothOf(
      this.#client.network.create({ name, labels }),
      this.#client.disk.copy(point.disks["boot"]!, { name, labels }, { wait: true, signal: AbortSignal.timeout(startWithin) }),
    );
    const arrival = await this.#client.machine.create(
      {
        name,
        labels,
        // Written out, because the SDK's own way waits until all of the point is in the pool.
        from: { kind: "oci", disk: disk.id, point: point.id },
        devices: [this.#client.machine.device.net({ name: "eth0", network, egress })],
      },
      { wait: true, signal: AbortSignal.timeout(startWithin) },
    );
    if (!("arrived" in arrival)) throw new Error("calledOff" in arrival ? arrival.why : "someone else changed the VM while it started");
    return arrival.arrived as OciMachine;
  }

  /** Starts GitHub's runner. The promise it answers with ends when the runner does. */
  async startRunner(machine: OciMachine, jit: string): Promise<{ ended: Promise<void> }> {
    const process = await this.#client.machine.spawn(machine, ["bash", "-c", runRunner], {
      user: "runner",
      cwd: "/home/runner",
      env: { HOME: "/home/runner" },
      keep: true,
      as: "runner",
    });
    await process.write(`${jit}\n`);
    await process.end();
    return { ended: this.#follow(machine, process) };
  }

  /** Takes up the runner of a VM again after the controller was restarted. Nothing when it is known to have ended; it may also turn out so at once in `ended`. */
  async joinRunner(machine: OciMachine): Promise<{ ended: Promise<void> } | undefined> {
    try {
      return { ended: this.#follow(machine, await this.#client.machine.join(machine, "runner")) };
    } catch (error) {
      if (failed(error, "missing") || failed(error, "conflict")) return undefined;
      throw error;
    }
  }

  /** Waits for the runner to end. The runner outlives a broken connection, so that alone does not count as its end. */
  async #follow(machine: OciMachine, process: Process): Promise<void> {
    let current = process;
    for (let tries = 0; ; ) {
      const since = Date.now();
      try {
        const drain = async (stream: AsyncIterable<Uint8Array>) => {
          for await (const _ of stream); // the runner writes to a file; only bash's own errors come here
        };
        const [exit] = await Promise.all([current.exit, drain(current.output), drain(current.errors)]);
        if (!("taken" in exit)) return;
        throw new TakenOver();
      } catch (error) {
        if (error instanceof TakenOver) throw error;
        if (failed(error, "missing")) return; // no such command any more, or no such VM
        if (Date.now() - since > 60_000) tries = 0;
        if (tries >= 10) throw error;
        await sleep(Math.min(200 * 2 ** tries, 10_000), undefined, { ref: false }); // must not keep a stopping controller alive
        tries += 1;
        const phase = await this.#client.machine.get(machine.id).then((found) => found.phase, (reason) => (failed(reason, "missing") ? "gone" : "unknown"));
        if (phase === "gone" || phase === "stopped") return;
        try {
          current = await this.#client.machine.join(machine, "runner");
        } catch (reason) {
          if (failed(reason, "missing")) return;
          this.#log("vm.join-failed", { job: machine.name, why: why(reason) });
        }
      }
    }
  }

  /** Whether the runner is running a job right now, asked in the VM itself. */
  async busy(machine: OciMachine): Promise<boolean> {
    return (await this.#client.machine.exec(machine, ["pgrep", "-x", "Runner.Worker"], { timeout: 10 })).code === 0;
  }

  /** Our agent in a job VM: the one that runs there already, or a new one. Both outlive the connection. */
  async agent(machine: OciMachine): Promise<Process> {
    try {
      return await this.#client.machine.join(machine, "dp-agent");
    } catch (error) {
      if (!failed(error, "missing")) throw error;
    }
    return this.#client.machine.spawn(machine, [dp, "agent"], { keep: true, as: "dp-agent" });
  }

  /** Stops the runner, the waiting step above `pid` and our agent. The rest of the VM runs on. */
  async freeze(machine: OciMachine, pid: number): Promise<void> {
    await this.#tell(machine, [dp, "freeze", "--pid", String(pid)]);
  }

  /** Lets them run again. Also for a VM a controller froze and did not live to thaw; does nothing where nothing is frozen. */
  async thaw(machine: OciMachine): Promise<void> {
    await this.#tell(machine, ["bash", "-c", `[ ! -e /sys/fs/cgroup/dp-frozen/cgroup.freeze ] || exec ${dp} thaw`]);
  }

  /** Ends the duplicates of the runner and the agent in a copy, and fails unless they are surely gone. */
  async clean(copy: OciMachine): Promise<void> {
    await this.#tell(copy, [dp, "clean-copy"]);
  }

  async #tell(machine: OciMachine, command: string[]): Promise<void> {
    const done = await this.#client.machine.exec(machine, command, { timeout: 20 });
    if (done.code === 0) return;
    let error = "";
    try {
      error = String(JSON.parse(new TextDecoder().decode(done.output)).error ?? "");
    } catch {} // it did not get as far as an answer
    throw new Error(error || `${command.slice(0, 2).join(" ")} ended with ${done.code}`);
  }

  /** Takes a point of the VM and answers once its instant has passed, which is seconds before the point is ready. */
  async capture(machine: OciMachine, name: string, labels: Labels, signal: AbortSignal): Promise<OciPoint> {
    const point = await this.#client.machine.capture(machine, { name, labels });
    // `capture` itself answers before the instant. virtax takes a copy of the point's disk only after it.
    for (;;) {
      try {
        await this.#client.disk.copy(point.disks["boot"]!, { name, labels }); // removed with the split: nobody should wait for it now
        return point;
      } catch (error) {
        if (!failed(error, "conflict")) throw error;
      }
      await sleep(25, undefined, { signal });
    }
  }

  /** Starts a command in a copy. */
  async start(copy: OciMachine, command: readonly string[], options: { user: string; cwd: string; env: Labels }): Promise<Process> {
    const process = await this.#client.machine.spawn(copy, [...command], options);
    await process.end(); // as in any step, there is nothing to read
    return process;
  }

  /** Starts what writes a copy's files to its output, as a tar. */
  async pack(copy: OciMachine, files: readonly string[], options: { user: string; cwd: string }): Promise<Process> {
    return this.start(copy, [dp, "pack", ...files], { ...options, env: {} });
  }

  /** The job VMs there are, by the name of their job. */
  async jobs(): Promise<Map<string, OciMachine>> {
    const machines = await this.#client.machine.list({ labels: { [label.role]: "job" } });
    return new Map(machines.filter((machine): machine is OciMachine => machine.kind === "oci").map((machine) => [machine.labels?.[label.job] ?? "", machine]));
  }

  /** Removes everything a job has: its VM, its copies, their disks, networks and points. Asking twice does no harm. */
  async remove(job: string): Promise<void> {
    await this.#removeAll((labels) => labels?.[label.job] === job);
  }

  /** Removes everything a split made. */
  async removeSplit(split: string): Promise<void> {
    await this.#removeAll((labels) => labels?.[label.split] === split);
  }

  /** Removes one copy with what only it has. */
  async removeCopy(name: string, split: string): Promise<void> {
    await this.#removeAll((labels, called) => called === name && labels?.[label.split] === split);
  }

  /** Removes what belongs to no job or split of these. They are read after the lists are, so that what started meanwhile is safe. */
  async sweep(jobs: () => ReadonlySet<string>, splits: () => ReadonlySet<string>): Promise<number> {
    return this.#removeAll((labels) => {
      const job = labels?.[label.job];
      const split = labels?.[label.split];
      return job !== undefined && labels?.[label.role] !== "template" && !(jobs().has(job) && (split === undefined || splits().has(split)));
    });
  }

  async #removeAll(ours: (labels: Labels | undefined, name: string | undefined) => boolean): Promise<number> {
    let removed = 0;
    let trouble: unknown;
    const each = async <Thing extends { id: string; name?: string | undefined; labels?: Labels | undefined }>(
      list: () => Promise<Thing[]>,
      remove: (thing: Thing) => Promise<unknown>,
    ) => {
      const things = (await list()).filter((thing) => ours(thing.labels, thing.name));
      await Promise.all(
        things.map(async (thing) => {
          try {
            await this.#insist(() => remove(thing));
            removed += 1;
          } catch (error) {
            trouble ??= error;
            this.#log("vm.not-removed", { id: thing.id, why: why(error) });
          }
        }),
      );
    };
    // In this order: a machine holds its disks and its network, a point holds the disks it was taken of.
    await each<Machine>(() => this.#client.machine.list(), async (machine) => {
      if (machine.phase !== "stopped") await this.#client.machine.stop(machine, { force: true, wait: true, signal: AbortSignal.timeout(20_000) });
      await this.#client.machine.remove(machine);
    });
    await each<Point>(() => this.#client.point.list(), (point) => this.#client.point.remove(point));
    await each<Disk>(() => this.#client.disk.list({ frozen: false }), (disk) => this.#client.disk.remove(disk));
    await each<Network>(() => this.#client.network.list(), (network) => this.#client.network.remove(network));
    if (trouble) throw trouble;
    return removed;
  }

  /** Does it again for a few seconds while the cluster is still letting go of something. What is gone already is fine. */
  async #insist(act: () => Promise<unknown>): Promise<void> {
    for (let tries = 0; ; tries += 1) {
      try {
        await act();
        return;
      } catch (error) {
        if (failed(error, "missing")) return;
        if (tries >= 6 || !(failed(error, "conflict") || failed(error, "unavailable"))) throw error;
        await sleep(100 * 2 ** tries);
      }
    }
  }
}
