import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { Listener } from "../src/listener.ts";
import { until } from "./help.ts";

/** A stand-in listener. `body` handles one message as `m`; `say` writes one. */
function listener(t: TestContext, body: string, options: { answerWithin?: number } = {}) {
  const script = `
    const say = (o) => process.stdout.write(JSON.stringify(o) + "\\n");
    const lines = require("node:readline").createInterface({ input: process.stdin });
    lines.on("line", (line) => { const m = JSON.parse(line); ${body} });
    lines.on("close", () => process.exit(0));`;
  const seen: string[] = [];
  const logs: string[] = [];
  const it = new Listener({
    command: [process.execPath, "-e", script],
    max: 3,
    firstWait: 20,
    ...options,
    log: (event, fields) => logs.push(`${event} ${JSON.stringify(fields ?? {})}`),
    events: {
      demand: (n) => seen.push(`demand ${n}`),
      started: (name, job) => seen.push(`started ${name} ${job.repository} ${job.runId}`),
      completed: (name, result) => seen.push(`completed ${name} ${result}`),
    },
  });
  it.start();
  t.after(() => it.stop());
  return { it, seen, logs, ready: () => until(() => logs.some((line) => line.startsWith("listener.ready"))) };
}

const ready = 'if (m.type === "capacity") say({ type: "ready", name: "dp" });';

test("the capacity is the first line, and events arrive", async (t) => {
  const { seen } = listener(t, `if (m.type === "capacity") {
    say({ type: "ready", name: "dp" }); say({ type: "demand", assigned: m.max }); say({ type: "new-in-a-later-version" });
    say({ type: "job_started", name: "a", repository: "o/r", runId: 7 }); say({ type: "job_completed", name: "a", result: "success" }); }`);
  await until(() => seen.length === 3);
  assert.deepEqual(seen, ["demand 3", "started a o/r 7", "completed a success"]);
});

test("each question gets its own answer, in any order, and no configuration is logged", async (t) => {
  const { it, ready: up, logs } = listener(t, `${ready}
    if (m.type === "new_runner") setTimeout(() => m.name === "bad" ? say({ type: "runner_failed", name: m.name, error: "no" }) : say({ type: "runner", name: m.name, jit: "s3cret-" + m.name }), m.name === "a" ? 60 : 1);
    if (m.type === "remove_runner") say({ type: "runner_removed", name: m.name, removed: m.name === "a" });`);
  await up();
  assert.deepEqual(await Promise.all([it.newRunner("a"), it.newRunner("b")]), ["s3cret-a", "s3cret-b"]);
  await assert.rejects(it.newRunner("bad"), /no/);
  assert.deepEqual(await Promise.all([it.removeRunner("a"), it.removeRunner("b")]), [true, false]);
  assert.ok(!logs.join().includes("s3cret"));
});

test("when it ends, open questions fail at once and it is started again", async (t) => {
  const { it, ready: up, logs } = listener(t, `${ready} if (m.type === "new_runner") process.exit(3);`);
  await up();
  await assert.rejects(it.newRunner("a"), /ended/);
  await assert.rejects(it.newRunner("a"), /not connected/);
  await until(() => logs.filter((line) => line.startsWith("listener.ready")).length === 2);
  assert.ok(logs.some((line) => line.includes("code 3")));
});

test("no answer is a failure", async (t) => {
  const { it, ready: up } = listener(t, ready, { answerWithin: 50 });
  await up();
  await assert.rejects(it.newRunner("a"), /in time/);
});

test("virtax's key does not reach it", async (t) => {
  process.env["VIRTAX_API_KEY"] = "k";
  t.after(() => delete process.env["VIRTAX_API_KEY"]);
  const { seen } = listener(t, 'say({ type: "demand", assigned: Object.keys(process.env).filter((n) => n.startsWith("VIRTAX_")).length });');
  await until(() => seen.length > 0);
  assert.deepEqual(seen, ["demand 0"]);
});

test("a program that is not there is tried again, not a crash", async (t) => {
  const logs: string[] = [];
  const it = new Listener({ command: ["/no/such/listener"], max: 1, firstWait: 10, log: (event) => logs.push(event), events: { demand() {}, started() {}, completed() {} } });
  it.start();
  t.after(() => it.stop());
  await until(() => logs.filter((event) => event === "listener.ended").length >= 2);
});
