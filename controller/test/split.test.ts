import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import type { OciMachine, Process } from "virtax";
import type { FakeExec, FakeRan } from "virtax/testing";
import { Agent } from "../src/agent.ts";
import { parse, Places, Splits, StillFrozen, type Request } from "../src/split.ts";
import { nothing, splitLimits, until, world } from "./help.ts";

const request: Request = {
  id: "s1",
  pid: 42,
  user: "runner",
  copies: 3,
  command: ["./t.sh", "--shard", "{index}/{total}"],
  cwd: "/home/runner/_work/r/r",
  env: { PATH: "/bin", CI: "true" },
  timeout: 60,
  files: [],
};

type Line = Record<string, unknown>;
const is = (exec: FakeExec, what: string) => exec.command.join(" ").includes(what);

/** A job VM, with the test deciding what the job's command does in the copies. */
async function split(t: TestContext, run: (exec: FakeExec) => FakeRan | Promise<FakeRan> | undefined = () => undefined, limits = splitLimits) {
  const all = await world(t, { run });
  const machine = await all.vms.fork("dp-1");
  const splits = new Splits(all.vms, limits, all.log);
  const said: Line[] = [];
  const cancel = new AbortController();
  const start = (change: Partial<Request> = {}) => splits.run("dp-1", machine, { ...request, ...change }, async (line) => void said.push(line), cancel.signal);
  const outcomes = () => said.filter((line) => line["type"] === "copy_done").sort((a, b) => Number(a["copy"]) - Number(b["copy"])).map((line) => line["outcome"]);
  const jobOnly = { machines: 1, disks: 1, networks: 1, points: 0 };
  return { ...all, machine, splits, said, cancel, start, outcomes, jobOnly };
}

test("each copy runs its share, blocked and on its own network, and nothing is left", async (t) => {
  const seen: { networks: Set<string>; egress: unknown[] } = { networks: new Set(), egress: [] };
  const { client, start, said, outcomes, execs, left, jobOnly, machine } = await split(t, (exec) => {
    if (!is(exec, "t.sh")) return undefined;
    return (async () => {
      const net = (await client.machine.get(exec.machine as OciMachine["id"])).devices.find((device) => device.kind === "net")!;
      seen.networks.add(net.network);
      seen.egress.push(net.egress);
      return { code: 0, output: `share ${exec.command.at(-1)}\n`, errors: "warning\n" };
    })();
  });
  await start();

  assert.deepEqual(outcomes(), ["passed", "passed", "passed"]);
  assert.deepEqual(said.at(-1), { type: "split_done", id: "s1", outcome: "passed" });
  assert.equal(said[0]!["type"], "started");
  const text = (stream: string) => said.filter((line) => line["stream"] === stream).map((line) => `${line["copy"]} ${Buffer.from(String(line["data"]), "base64")}`).sort();
  assert.deepEqual(text("out"), ["1 share 1/3\n", "2 share 2/3\n", "3 share 3/3\n"]);
  assert.equal(text("err").length, 3);

  assert.equal(seen.networks.size, 3);
  assert.ok(seen.egress.every((egress) => egress === false || (Array.isArray(egress) && egress.length === 0)), JSON.stringify(seen.egress));
  const command = execs.find((exec) => is(exec, "t.sh"))!;
  assert.equal(command.user, "runner");
  assert.equal(command.cwd, request.cwd);
  assert.equal(command.env["CI"], "true");
  assert.equal(command.env["DP_TOTAL"], "3");

  const order = execs.map((exec) => (is(exec, "freeze --pid 42") ? "freeze" : is(exec, "dp thaw") ? "thaw" : is(exec, "clean-copy") ? "clean" : is(exec, "t.sh") ? "run" : "")).filter(Boolean);
  assert.deepEqual(order.slice(0, 2), ["freeze", "thaw"]);
  assert.ok(execs.filter((exec) => is(exec, "clean-copy") || is(exec, "t.sh")).every((exec) => exec.machine !== machine.id), "never in the original");
  assert.deepEqual(await left(), jobOnly);
});

test("one copy that fails makes the split fail, with its code", async (t) => {
  const { start, said, outcomes } = await split(t, (exec) => (is(exec, "t.sh") ? (is(exec, "2/3") ? { code: 7 } : is(exec, "3/3") ? { signal: "KILL" } : { code: 0 }) : undefined));
  await start();
  assert.deepEqual(outcomes(), ["passed", "failed", "failed"]);
  assert.deepEqual(said.filter((line) => line["type"] === "copy_done").map((line) => line["code"]).sort(), [0, 137, 7]);
  assert.equal(said.at(-1)!["outcome"], "failed");
});

test("the files asked for are sent before a copy is done, also from one that failed", async (t) => {
  const { start, said, outcomes, execs, left, jobOnly } = await split(t, (exec) =>
    is(exec, "dp pack") ? { code: 0, output: "tar", errors: "a note\n" } : is(exec, "t.sh") ? { code: is(exec, "2/2") ? 1 : 0 } : undefined,
  );
  await start({ copies: 2, files: ["reports/*.xml", "log"] });
  assert.deepEqual(outcomes(), ["passed", "failed"]);
  for (const copy of [1, 2]) {
    const lines = said.filter((line) => line["copy"] === copy);
    assert.deepEqual(lines.find((line) => line["type"] === "files"), { type: "files", id: "s1", copy, data: Buffer.from("tar").toString("base64") });
    assert.equal(lines.at(-1)!["type"], "copy_done");
  }
  const packs = execs.filter((exec) => is(exec, "dp pack"));
  assert.deepEqual(packs[0]!.command.slice(-3), ["pack", "reports/*.xml", "log"]);
  assert.ok(packs.every((exec) => exec.user === "runner" && exec.cwd === request.cwd), "with no more rights than the job has");
  assert.deepEqual(await left(), jobOnly);
});

test("a copy that passed but could not send its files is not passed", async (t) => {
  const { start, said, outcomes } = await split(t, (exec) => (is(exec, "dp pack") ? { code: 1 } : is(exec, "t.sh") ? { code: is(exec, "2/2") ? 7 : 0 } : undefined));
  await start({ copies: 2, files: ["log"] });
  assert.deepEqual(outcomes(), ["lost", "failed"]);
  assert.ok(said.filter((line) => line["type"] === "copy_done").every((line) => line["error"] === "its files could not be sent"));
  assert.equal(said.at(-1)!["outcome"], "failed");
});

test("a copy whose runner may be alive is lost, and its command never runs", async (t) => {
  let cleaned = 0;
  const { start, said, outcomes, execs, left, jobOnly } = await split(t, (exec) => {
    if (is(exec, "clean-copy")) return (cleaned += 1) === 1 ? { code: 1, output: '{"type":"error","error":"Runner.Worker is alive"}\n' } : { code: 0 };
    return is(exec, "t.sh") ? { code: 0 } : undefined;
  });
  await start();
  assert.deepEqual(outcomes().sort(), ["lost", "passed", "passed"]);
  assert.equal(said.at(-1)!["outcome"], "failed");
  assert.ok(said.some((line) => line["error"] === "it could not be made ready (Runner.Worker is alive)"));
  assert.equal(execs.filter((exec) => is(exec, "t.sh")).length, 2);
  assert.deepEqual(await left(), jobOnly);
});

test("a copy that stops answering is lost, not passed", async (t) => {
  const { vms, start, said, outcomes, left, jobOnly } = await split(t, (exec) => (is(exec, "t.sh") ? { code: 0 } : undefined));
  const real = vms.start.bind(vms);
  // The fake keeps the commands of a stopped VM open, so the broken connection is played here. Seen on a server too.
  vms.start = async (copy, command, options) => {
    const process = await real(copy, command, options);
    return options.env["DP_INDEX"] === "1" ? { ...process, output: process.output, errors: process.errors, exit: Promise.reject(new Error("broken")) } : process;
  };
  await start();
  assert.deepEqual(outcomes(), ["lost", "passed", "passed"]);
  assert.ok(said.some((line) => line["error"] === "it stopped answering (broken)"));
  assert.equal(said.at(-1)!["outcome"], "failed");
  assert.deepEqual(await left(), jobOnly);
});

test("a command that runs too long is timed out", async (t) => {
  const { start, outcomes, left, jobOnly } = await split(t, (exec) => (is(exec, "t.sh") ? (is(exec, "1/2") ? new Promise<FakeRan>(() => {}) : { code: 0 }) : undefined));
  await start({ copies: 2, timeout: 1 });
  assert.deepEqual(outcomes(), ["timed_out", "passed"]);
  assert.deepEqual(await left(), jobOnly);
});

test("a cancel ends every copy and leaves nothing", async (t) => {
  const { start, outcomes, cancel, execs, left, jobOnly, splits } = await split(t, (exec) => (is(exec, "t.sh") ? new Promise<FakeRan>(() => {}) : undefined));
  const running = start();
  await until(() => execs.filter((exec) => is(exec, "t.sh")).length === 3);
  cancel.abort();
  await running;
  assert.deepEqual(outcomes(), ["cancelled", "cancelled", "cancelled"]);
  assert.deepEqual(await left(), jobOnly);
  assert.equal(splits.active.size, 0);
});

test("when freezing fails the runner is thawed and no split is made", async (t) => {
  const { start, said, execs, left, jobOnly } = await split(t, (exec) => (is(exec, "dp freeze") ? { code: 1, output: '{"type":"error","error":"not the runner\'s"}\n' } : undefined));
  await start();
  assert.deepEqual(said, [{ type: "refused", id: "s1", error: "not the runner's" }]);
  assert.ok(execs.some((exec) => is(exec, "dp thaw")));
  assert.deepEqual(await left(), jobOnly);
});

test("a capture that never happens ends with a thaw", async (t) => {
  const all = await split(t, undefined, { ...splitLimits, frozenMs: 40 });
  all.vms.capture = (_machine, _name, _labels, signal) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(new Error("no point in time"))));
  await all.start();
  assert.equal(all.said[0]!["type"], "refused");
  assert.ok(all.execs.some((exec) => is(exec, "dp thaw")));
});

test("the thaw is tried again, and a runner that stays frozen is reported", async (t) => {
  let thaws = 0;
  let works = 3;
  const { start, said } = await split(t, (exec) => (is(exec, "dp thaw") ? { code: (thaws += 1) >= works ? 0 : 1 } : undefined));
  await start({ copies: 1 });
  assert.equal(thaws, 3);
  assert.equal(said.at(-1)!["outcome"], "passed");
  works = Infinity;
  await assert.rejects(start({ id: "s2" }), StillFrozen);
});

test("more copies than there are places are refused; splits wait for each other", async (t) => {
  const ends: (() => void)[] = [];
  const { start, said, execs } = await split(t, (exec) => (is(exec, "t.sh") ? new Promise<FakeRan>((resolve) => ends.push(() => resolve({ code: 0 }))) : undefined));
  await start({ copies: 5 });
  assert.match(String(said[0]!["error"]), /allows 4/);
  const first = start({ id: "a", copies: 3 });
  const second = start({ id: "b", copies: 2 });
  await until(() => ends.length === 3);
  await sleep(30);
  assert.equal(execs.filter((exec) => is(exec, "dp freeze")).length, 1, "the second is not frozen while it waits");
  for (const end of ends.splice(0)) end();
  await first;
  await until(() => ends.length === 2);
  for (const end of ends) end();
  await second;
});

test("a sweep leaves a running split alone and removes one of a dead controller", async (t) => {
  const { client, start, execs, vms, splits, cancel, left, jobOnly } = await split(t, (exec) => (is(exec, "t.sh") ? new Promise<FakeRan>(() => {}) : undefined));
  const running = start();
  await until(() => execs.filter((exec) => is(exec, "t.sh")).length === 3);
  await client.network.create({ labels: { "dp.role": "copy", "dp.job": "dp-1", "dp.split": "dead" } });
  assert.equal(await vms.sweep(() => new Set(["dp-1"]), () => splits.active), 1);
  assert.equal((await left()).machines, 4);
  cancel.abort();
  await running;
  assert.deepEqual(await left(), jobOnly);
});

test("the end of a job ends its split first", async (t) => {
  const { client, controller, runners, vms, left, execs } = await world(t, { run: (exec) => (is(exec, "t.sh") ? new Promise<FakeRan>(() => {}) : undefined) });
  const { process, says } = conversation();
  vms.agent = async () => process;
  const pool = controller();
  pool.open();
  pool.demand(1);
  await until(() => runners.length === 1);
  says({ type: "hello" }, { type: "split", ...request });
  await until(() => execs.filter((exec) => is(exec, "t.sh")).length === 3);
  assert.equal((await client.machine.list()).length, 4);
  pool.demand(0);
  runners[0]!.end();
  await pool.settled();
  assert.deepEqual(await left(), nothing);
});

/** An agent the test speaks for. */
function conversation() {
  const heard: Line[] = [];
  const waiting: Uint8Array[] = [];
  let wake = () => {};
  const { promise: exit, resolve } = Promise.withResolvers<{ code: number }>();
  let open = true;
  const process = {
    output: (async function* () {
      while (open || waiting.length > 0) {
        if (waiting.length > 0) yield waiting.shift()!;
        else await new Promise<void>((go) => (wake = go));
      }
    })(),
    errors: (async function* () {})(),
    write: async (line: string) => void heard.push(JSON.parse(line)),
    close: async () => {},
    exit,
  } as unknown as Process;
  const says = (...lines: Line[]) => {
    for (const line of lines) waiting.push(new TextEncoder().encode(`${JSON.stringify(line)}\n`));
    wake();
  };
  const end = () => {
    open = false;
    resolve({ code: 1 });
    wake();
  };
  return { process, heard, says, end };
}

test("the agent: nothing before hello counts, cancel cancels, bad requests are refused, a new one follows a dead one", async (t) => {
  const { vms, machine, splits, log, execs, left, jobOnly, logs } = await split(t, (exec) => (is(exec, "t.sh") ? new Promise<FakeRan>(() => {}) : undefined));
  const talks = [conversation(), conversation()];
  let started = 0;
  vms.agent = async () => talks[started++]!.process;
  const agent = new Agent(vms, splits, "dp-1", machine, log, () => assert.fail("not broken"));
  const [first, second] = talks as [ReturnType<typeof conversation>, ReturnType<typeof conversation>];
  await until(() => first.heard.length === 1);
  assert.deepEqual(first.heard[0], { type: "reset" });

  first.says({ type: "split", ...request, id: "old" }, { type: "hello" }, { type: "split", id: "bad" }, { type: "split", ...request });
  await until(() => execs.filter((exec) => is(exec, "t.sh")).length === 3);
  assert.ok(first.heard.some((line) => line["type"] === "refused" && line["id"] === "bad"));
  assert.ok(!logs.join().includes('"old"'));
  first.says({ type: "cancel", id: "s1" });
  await until(() => first.heard.some((line) => line["type"] === "split_done"));

  first.says({ type: "split", ...request, id: "s2" });
  await until(() => execs.filter((exec) => is(exec, "t.sh")).length === 6);
  first.end();
  await until(() => second.heard.length === 1);
  assert.deepEqual(await left(), jobOnly, "the split went with its agent");
  await agent.stop();
});

test("requests are checked", () => {
  assert.equal(typeof parse({ ...request }), "object");
  for (const change of [{ id: "a b" }, { id: "../x" }, { copies: 0 }, { copies: 1.5 }, { command: [] }, { command: ["a\0"] }, { command: "x" }, { cwd: "x" }, { env: { A: 1 } }, { env: null }, { timeout: 0 }, { files: "x" }, { files: [1] }, { pid: -1 }, { user: "" }])
    assert.equal(typeof parse({ ...request, ...change }), "string", JSON.stringify(change));
});

test("places are given in order, and giving up lets the next one in", async () => {
  const places = new Places(4);
  const never = new AbortController().signal;
  const back = await places.take(3, never);
  const impatient = new AbortController();
  const got: string[] = [];
  const big = places.take(4, impatient.signal).then(() => got.push("big"), () => got.push("gave up"));
  const small = places.take(1, never).then(() => got.push("small"));
  await sleep(5);
  assert.deepEqual(got, []);
  impatient.abort();
  await Promise.all([big, small]);
  assert.deepEqual(got.sort(), ["gave up", "small"]);
  back();
  back(); // twice does not give more
  await (await places.take(3, never))();
  await assert.rejects(places.take(1, AbortSignal.abort()));
});
