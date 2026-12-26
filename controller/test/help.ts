import type { TestContext } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { connect, type Client } from "virtax";
import { control, type ControlOptions, type FakeExec, type FakeRan } from "virtax/testing";
import type { GitHub } from "../src/listener.ts";
import { Pool, type Limits } from "../src/pool.ts";
import { Splits } from "../src/split.ts";
import { Vms } from "../src/vms.ts";

export async function until(what: () => boolean | Promise<boolean>, within = 5000): Promise<void> {
  const end = Date.now() + within;
  while (!(await what())) {
    if (Date.now() > end) throw new Error(`it did not happen within ${within} ms: ${what}`);
    await sleep(5);
  }
}

/** A runner started in a fake VM. `end()` ends it. */
export interface Runner {
  readonly exec: FakeExec;
  end(): void;
}

/** virtax's fake control plane with a template in it, and a GitHub that is an object. */
export async function world(t: TestContext, options: { handlers?: ControlOptions["handlers"]; run?: (exec: FakeExec) => FakeRan | Promise<FakeRan> | undefined; limits?: Partial<Limits> } = {}) {
  const runners: Runner[] = [];
  const execs: FakeExec[] = [];
  const state = { worker: false }; // whether a job runs in the VMs
  const fake = await control({
    ...(options.handlers ? { handlers: options.handlers } : {}),
    exec: (exec) => {
      execs.push(exec);
      const ran = options.run?.(exec);
      if (ran) return ran;
      if (exec.command[0] === "pgrep") return { code: state.worker ? 0 : 1 };
      if (!exec.command.at(-1)?.includes("run.sh")) return { code: 0 };
      return new Promise<FakeRan>((resolve) => runners.push({ exec, end: () => resolve({ code: 0 }) }));
    },
  });
  const client = await connect({ endpoint: "http://fake.test", apiKey: "k" });
  t.after(async () => {
    for (const runner of runners) runner.end();
    await client.close();
    await fake.close();
  });

  const labels = { "dp.role": "template", "dp.built": "1" };
  const image = await client.image.oci("ghcr.io/actions/actions-runner:1");
  const first = await client.machine.create({ from: image, cpus: 2 });
  await client.machine.until(first, "running");
  const template = await client.machine.capture(first, { labels }, { wait: true });
  await client.machine.stop(first, { wait: true });
  await client.machine.remove(first, { disks: "all" });

  const asked: string[] = [];
  const github: GitHub & { jit: (name: string) => Promise<string>; removal: (name: string) => Promise<boolean> } = {
    jit: async (name) => `jit-${name}`,
    removal: async () => true,
    newRunner(name) {
      asked.push(`new ${name}`);
      return this.jit(name);
    },
    removeRunner(name) {
      asked.push(`remove ${name}`);
      return this.removal(name);
    },
  };
  const logs: string[] = [];
  const log = (event: string, fields?: object) => void logs.push(`${event} ${JSON.stringify(fields ?? {})}`);
  const limits: Limits = { max: 2, idleMs: 60_000, jobMs: 3_600_000, endMs: 5000, retryMs: 20, ...options.limits };
  const vms = new Vms(client, log);
  /** A controller, as after a start. */
  const controller = (takenOver?: () => void) => {
    const pool = new Pool(vms, new Splits(vms, splitLimits, log), github, limits, log, takenOver);
    t.after(() => pool.close());
    return pool;
  };
  return { client, vms, log, runners, execs, github, asked, logs, state, template, controller, left: () => left(client) };
}

/** What there is besides the template. */
export async function left(client: Client): Promise<{ machines: number; disks: number; networks: number; points: number }> {
  const [machines, disks, networks, points] = await Promise.all([client.machine.list(), client.disk.list({ frozen: false }), client.network.list(), client.point.list()]);
  return { machines: machines.length, disks: disks.length, networks: networks.length, points: points.length - 1 };
}

export const splitLimits = { copies: 4, frozenMs: 5000, thawAgainMs: 1 };

export const nothing = { machines: 0, disks: 0, networks: 0, points: 0 };
