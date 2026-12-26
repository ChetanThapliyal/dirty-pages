import { setTimeout as sleep } from "node:timers/promises";
import type { OciMachine, Process } from "virtax";
import { objects } from "./lines.ts";
import { why, type Log } from "./log.ts";
import { parse, StillFrozen, type Splits } from "./split.ts";
import type { Vms } from "./vms.ts";

/** Speaks with the agent in one job VM and carries out what it asks. */
export class Agent {
  readonly #vms: Vms;
  readonly #splits: Splits;
  readonly #job: string;
  readonly #machine: OciMachine;
  readonly #log: Log;
  /** Aborted when the job is over. */
  readonly #over = new AbortController();
  readonly #work: Promise<void>;

  /** `broken` is called when the job cannot go on. */
  constructor(vms: Vms, splits: Splits, job: string, machine: OciMachine, log: Log, broken: (why: string) => void) {
    this.#vms = vms;
    this.#splits = splits;
    this.#job = job;
    this.#machine = machine;
    this.#log = log;
    this.#work = this.#run().catch((error) => {
      if (error instanceof StillFrozen) broken(error.message);
      else this.#log("agent.lost", { job, why: why(error) }); // the job goes on, and can no longer split
    });
  }

  /** Cancels what is going on and waits until nothing of it is left. */
  async stop(): Promise<void> {
    this.#over.abort(new Error("the job is over"));
    await this.#work;
  }

  async #run(): Promise<void> {
    for (let tries = 0; !this.#over.signal.aborted; tries += 1) {
      const since = Date.now();
      try {
        await this.#serve(await this.#vms.agent(this.#machine));
      } catch (error) {
        if (error instanceof StillFrozen) throw error;
        if (this.#over.signal.aborted) return;
        if (Date.now() - since > 60_000) tries = 0;
        if (tries >= 5) throw error;
        this.#log("agent.ended", { job: this.#job, why: why(error) });
      }
      await sleep(200 * 2 ** tries, undefined, { signal: this.#over.signal, ref: false }).catch(() => {});
    }
  }

  /** Until the connection or the job ends. */
  async #serve(process: Process): Promise<void> {
    const gone = new AbortController();
    const over = AbortSignal.any([this.#over.signal, gone.signal]);
    const cancels = new Map<string, AbortController>();
    let greeted = false;
    let last: Promise<unknown> = Promise.resolve(); // one split of a job after the other
    let frozen: StillFrozen | undefined;

    let writes: Promise<unknown> = Promise.resolve();
    const send = (message: object): Promise<void> => {
      const written = writes.then(() => {
        over.throwIfAborted();
        return process.write(`${JSON.stringify(message)}\n`);
      });
      writes = written.catch(() => {});
      return written;
    };

    const take = (message: Record<string, unknown>) => {
      if (message["type"] === "hello") {
        greeted = true;
        return;
      }
      if (!greeted) return; // said to the controller before this one
      const id = String(message["id"]);
      if (message["type"] === "cancel") cancels.get(id)?.abort(new Error("the step ended"));
      if (message["type"] !== "split") return;
      const request = parse(message);
      if (typeof request === "string") {
        void send({ type: "refused", id, error: request }).catch(() => {});
        return;
      }
      const cancel = new AbortController();
      cancels.set(id, cancel);
      last = last
        .then(() => this.#splits.run(this.#job, this.#machine, request, send, AbortSignal.any([over, cancel.signal])))
        .catch((error) => {
          if (!(error instanceof StillFrozen)) return this.#log("split.failed", { job: this.#job, split: id, why: why(error) });
          frozen = error;
          gone.abort(error);
        })
        .finally(() => cancels.delete(id));
    };

    const { promise: stopped, resolve } = Promise.withResolvers<void>();
    over.addEventListener("abort", () => resolve(), { once: true });
    if (over.aborted) resolve();
    const reading = (async () => {
      for await (const message of objects(process.output, (reason) => this.#log("agent.bad-line", { job: this.#job, reason }))) take(message);
      const exit = await process.exit;
      if (!("taken" in exit)) throw new Error(`it ended: ${JSON.stringify(exit)}`);
    })();
    try {
      await send({ type: "reset" }); // it ends what an earlier controller had begun, and answers `hello`
      await Promise.race([reading, stopped]);
    } finally {
      gone.abort(new Error("the agent is gone"));
      reading.catch(() => {});
      await last;
      if (this.#over.signal.aborted) await process.close().catch(() => {});
    }
    if (frozen) throw frozen;
  }
}
