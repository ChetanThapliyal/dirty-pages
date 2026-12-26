import assert from "node:assert/strict";
import { test } from "node:test";
import { objects } from "../src/lines.ts";

async function read(...chunks: (string | Uint8Array)[]) {
  const bad: string[] = [];
  const got: unknown[] = [];
  const stream = (async function* () {
    for (const chunk of chunks) yield typeof chunk === "string" ? new TextEncoder().encode(chunk) : chunk;
  })();
  for await (const value of objects(stream, (reason) => bad.push(reason))) got.push(value);
  return { got, bad };
}

test("lines arrive in any pieces, also in the middle of a character", async () => {
  const bytes = new TextEncoder().encode('{"a":"é"}\n{"b":1}\n');
  assert.deepEqual((await read(...[...bytes].map((byte) => Uint8Array.of(byte)))).got, [{ a: "é" }, { b: 1 }]);
});

test("what is no object is skipped, and never repeated in the reason", async () => {
  const { got, bad } = await read('secret\n[1]\nnull\n\n{"ok":true}\n');
  assert.deepEqual(got, [{ ok: true }]);
  assert.equal(bad.length, 3);
  assert.ok(!bad.join().includes("secret"));
});

test("a line that is too long is skipped to its end, once", async () => {
  const long = "x".repeat(200 * 1024);
  const { got, bad } = await read(long, long, long, long, '{"no":1}\n{"ok":true}\n');
  assert.deepEqual(got, [{ ok: true }]);
  assert.equal(bad.length, 1);
});
