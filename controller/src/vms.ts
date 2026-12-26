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

  /** A job VM: a fork of the template, on a network of its own. */
  async fork(name: string): Promise<OciMachine> {
    const labels = { [label.role]: "job", [label.job]: name };
    const template = await this.template();
    // Both have to be decided before either's failure is told: what is still being made then could not be cleaned up.
    const [network, disk] = await bothOf(
      this.#client.network.create({ name, labels }),
      this.#client.disk.copy(template.disks["boot"]!, { name, labels }, { wait: true, signal: AbortSignal.timeout(startWithin) }),
    );
    const arrival = await this.#client.machine.create(
      {
        name,
        labels,
        from: { kind: "oci", disk: disk.id, point: template.id },
        devices: [this.#client.machine.device.net({ name: "eth0", network })],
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

  /** Lets a runner run that a controller froze and did not live to thaw. */
  async thaw(machine: OciMachine): Promise<void> {
    await this.#client.machine.exec(machine, ["bash", "-c", "f=/sys/fs/cgroup/dp-frozen/cgroup.freeze; [ ! -e $f ] || echo 0 > $f"], { timeout: 10 });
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

  /** Removes what belongs to no job of `keep()`, which is read after the lists are, so that a job started meanwhile is safe. */
  async sweep(keep: () => ReadonlySet<string>): Promise<number> {
    return this.#removeAll((labels) => {
      const job = labels?.[label.job];
      return job !== undefined && labels?.[label.role] !== "template" && !keep().has(job);
    });
  }

  async #removeAll(ours: (labels: Readonly<Record<string, string>> | undefined) => boolean): Promise<number> {
    let removed = 0;
    let trouble: unknown;
    const each = async <Thing extends { id: string; labels?: Readonly<Record<string, string>> | undefined }>(
      list: () => Promise<Thing[]>,
      remove: (thing: Thing) => Promise<unknown>,
    ) => {
      const things = (await list()).filter((thing) => ours(thing.labels));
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
