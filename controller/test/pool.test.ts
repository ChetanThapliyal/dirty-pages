import assert from "node:assert/strict";
import { test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { Failed } from "virtax/testing";
import { Vms } from "../src/vms.ts";
import { nothing, until, world } from "./help.ts";

const job = { jobId: "1", repository: "o/r", runId: "7", job: "test" };

test("a job gets a fork of the template with a network of its own, and leaves nothing", async (t) => {
  const { client, runners, controller, left, logs } = await world(t);
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);

  const [name] = [...pool.names];
  const [machine] = await client.machine.list({ labels: { "dp.role": "job", "dp.job": name! } });
  assert.equal(machine!.cpus, 2);
  assert.deepEqual(await left(), { machines: 1, disks: 1, networks: 1, points: 0 });

  const { exec } = runners[0]!;
  assert.equal(new TextDecoder().decode(exec.input), `jit-${name}\n`);
  assert.equal(exec.user, "runner");
  assert.ok(!JSON.stringify([exec.command, exec.env, logs]).includes("jit-"), "the configuration is on standard input only");

  pool.started(name!, job);
  pool.demand(0);
  runners[0]!.end();
  await pool.settled();
  assert.deepEqual(await left(), nothing);
  assert.equal((await client.point.list()).length, 1);
});

test("demand is a target: repeating it adds nothing, and the limit holds", async (t) => {
  const { runners, controller } = await world(t);
  const pool = controller();
  pool.open();
  for (let n = 0; n < 5; n += 1) pool.demand(9);
  await until(() => runners.length === 2);
  await sleep(50);
  assert.equal(pool.names.size, 2);
  assert.equal(runners.length, 2);
});

test("when a job ends and more are waiting, the next VM starts", async (t) => {
  const { runners, controller } = await world(t, { limits: { max: 1 } });
  const pool = controller();
  pool.open();
  pool.demand(2);
  await until(() => runners.length === 1);
  const [first] = [...pool.names];
  pool.completed(first!, "success");
  runners[0]!.end();
  await until(() => runners.length === 2);
  assert.ok(!pool.names.has(first!));
});

test("a runner nobody needs is taken away once GitHub agrees", async (t) => {
  const { runners, controller, github, asked, left } = await world(t, { limits: { idleMs: 30 } });
  let refusals = 0;
  github.removal = async () => ++refusals > 2;
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  await sleep(100);
  assert.deepEqual(asked.filter((line) => line.startsWith("remove")), [], "it is needed, so it stays");
  pool.demand(0);
  await until(() => refusals === 2);
  assert.equal((await left()).machines, 1, "GitHub refused, so it stays");
  await until(async () => (await left()).machines === 0);
  assert.equal(refusals, 3);
});

test("a busy runner is never taken away, whatever the demand", async (t) => {
  const { runners, controller, asked } = await world(t, { limits: { idleMs: 20 } });
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  pool.started([...pool.names][0]!, job);
  pool.demand(0);
  await sleep(120);
  assert.equal(pool.names.size, 1);
  assert.ok(!asked.some((line) => line.startsWith("remove")));
});

test("a VM that cannot start is cleaned up and tried again, one at a time", async (t) => {
  let tries = 0;
  const { runners, controller, left, logs } = await world(t, {
    handlers: {
      "Disk.Copy": () => {
        tries += 1;
        throw new Failed("exhausted", "no room");
      },
    },
  });
  const pool = controller();
  pool.open();
  pool.demand(2);
  await until(() => tries >= 5);
  assert.equal(runners.length, 0);
  assert.ok(pool.names.size <= 1, "after a failure only one is tried");
  pool.close();
  await pool.settled();
  assert.deepEqual(await left(), nothing);
  assert.ok(logs.some((line) => line.includes("no room")));
});

test("no configuration from GitHub: the VM goes, and the next try works", async (t) => {
  const { runners, controller, github, left } = await world(t);
  let tries = 0;
  github.jit = async (name) => {
    tries += 1;
    if (tries === 1) throw new Error("GitHub is down");
    return `jit-${name}`;
  };
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  await until(async () => (await left()).machines === 1);
  assert.deepEqual(await left(), { machines: 1, disks: 1, networks: 1, points: 0 });
});

test("a runner that does not end after its job is ended", async (t) => {
  const { runners, controller, left } = await world(t, { limits: { endMs: 30 } });
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  pool.demand(0);
  pool.completed([...pool.names][0]!, "success");
  await pool.settled();
  assert.deepEqual(await left(), nothing);
});

test("a job that runs for too long is ended", async (t) => {
  const { runners, controller, left } = await world(t, { limits: { jobMs: 30, idleMs: 20 } });
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  pool.started([...pool.names][0]!, job);
  pool.demand(0);
  await until(() => pool.names.size === 0);
  assert.deepEqual(await left(), nothing);
});

test("after a crash the next controller goes on with a running job and removes the rest", async (t) => {
  const { client, runners, execs, controller, state, left, asked } = await world(t, { limits: { endMs: 20 } });
  const before = controller();
  before.open();
  before.demand(1);
  await until(() => runners.length === 1);
  const [name] = [...before.names];
  before.close(); // as if killed: nothing of it acts any more

  await client.network.create({ labels: { "dp.role": "job", "dp.job": "dp-cut-off" } }); // a VM whose start was cut off
  await new Vms(client, () => {}).fork("dp-lost"); // a VM without a runner
  const theirs = await client.network.create({ name: "not ours" });

  state.worker = true;
  const after = controller();
  await after.recover();
  after.open();
  await until(async () => (await client.machine.list()).length === 1);
  assert.deepEqual((await client.machine.list()).map((machine) => machine.labels?.["dp.job"]), [name]);
  assert.ok(execs.some((exec) => exec.command.at(-1)!.includes("cgroup.freeze")), "a frozen runner is thawed");
  after.demand(1);
  await sleep(30);
  assert.equal(asked.filter((line) => line.startsWith("new")).length, 1, "no second VM for the same job");

  after.demand(0);
  after.completed(name!, "succeeded"); // virtax's fake never ends a joined command, so GitHub's word has to do
  await after.settled();
  assert.deepEqual(await left(), { ...nothing, networks: 1 });
  assert.equal((await client.network.get(theirs)).name, "not ours");
});

test("a controller whose runner another one took stops, and leaves the VM alone", async (t) => {
  const { runners, controller, left } = await world(t);
  let told = 0;
  const first = controller(() => (told += 1));
  first.open();
  first.demand(1);
  await until(() => runners.length === 1);
  const second = controller();
  await second.recover();
  await until(() => told === 1);
  first.demand(2);
  await first.settled();
  assert.equal(first.names.size, 0);
  assert.equal((await left()).machines, 1);
  assert.equal(second.names.size, 1);
});

test("a sweep leaves the jobs there are and the template alone", async (t) => {
  const { client, runners, controller, left } = await world(t);
  const { Vms } = await import("../src/vms.ts");
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  await client.network.create({ labels: { "dp.role": "copy", "dp.job": "gone", "dp.split": "s" } });
  assert.equal(await new Vms(client, () => {}).sweep(() => pool.names, () => new Set()), 1);
  assert.deepEqual(await left(), { machines: 1, disks: 1, networks: 1, points: 0 });
});
