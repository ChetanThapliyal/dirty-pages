import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { objects } from "./lines.ts";
import { why, type Log } from "./log.ts";

export interface GitHubEvents {
  demand(assigned: number): void;
  started(name: string, job: { jobId: string; repository: string; runId: string; job: string }): void;
  completed(name: string, result: string): void;
}

/** What the pool needs of GitHub. */
export interface GitHub {
  /** A configuration for one runner that takes one job. It is a secret. */
  newRunner(name: string): Promise<string>;
  /** True when GitHub no longer has the runner; false when it may be running a job. */
  removeRunner(name: string): Promise<boolean>;
}

type Waiter = { resolve: (value: never) => void; reject: (error: Error) => void };

const text = (value: unknown): string => (typeof value === "string" || typeof value === "number" ? String(value) : "");

/** Runs the listener program, starts it again when it ends, and speaks docs/protocol.md section 1 with it. */
export class Listener implements GitHub {
  readonly #command: readonly string[];
  readonly #max: number;
  readonly #events: GitHubEvents;
  readonly #log: Log;
  readonly #answerWithin: number;
  readonly #firstWait: number;
  readonly #runners = new Map<string, Waiter>();
  readonly #removals = new Map<string, Waiter>();
  #child: ChildProcessWithoutNullStreams | undefined;
  #ready = false;
  #stopped = false;
  #retry: NodeJS.Timeout | undefined;
  #tries = 0;

  constructor(options: {
    command: readonly string[];
    max: number;
    events: GitHubEvents;
    log: Log;
    answerWithin?: number;
    firstWait?: number;
  }) {
    this.#command = options.command;
    this.#max = options.max;
    this.#events = options.events;
    this.#log = options.log;
    this.#answerWithin = options.answerWithin ?? 60_000;
    this.#firstWait = options.firstWait ?? 1000;
  }

  start(): void {
    const [program, ...args] = this.#command;
    // The listener gets its own settings and nothing of virtax's.
    const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith("VIRTAX_")));
    const child = spawn(program!, args, { env, stdio: ["pipe", "pipe", "pipe"] });
    this.#child = child;
    child.stderr.pipe(process.stderr, { end: false });
    child.stdin.on("error", () => {}); // its end is handled once, below
    let over = false;
    const ended = (how: string) => {
      if (over) return;
      over = true;
      this.#ended(how);
    };
    child.once("error", (error) => ended(error.message));
    child.once("close", (code, signal) => ended(signal ?? `code ${code}`));
    this.#send({ type: "capacity", max: this.#max });
    void this.#read(child);
  }

  /** Lets the listener end by itself, and does not start it again. */
  async stop(): Promise<void> {
    this.#stopped = true;
    clearTimeout(this.#retry);
    const child = this.#child;
    if (!child) return;
    const closed = new Promise<void>((resolve) => child.once("close", () => resolve()));
    child.stdin.end();
    const late = setTimeout(() => child.kill("SIGKILL"), 10_000);
    await closed;
    clearTimeout(late);
  }

  newRunner(name: string): Promise<string> {
    return this.#ask(this.#runners, name, { type: "new_runner", name });
  }

  removeRunner(name: string): Promise<boolean> {
    return this.#ask(this.#removals, name, { type: "remove_runner", name });
  }

  #ask<Answer>(waiters: Map<string, Waiter>, name: string, message: object): Promise<Answer> {
    if (!this.#child || !this.#ready) return Promise.reject(new Error("the listener is not connected"));
    return new Promise<Answer>((resolve, reject) => {
      const late = setTimeout(() => {
        waiters.delete(name);
        reject(new Error("the listener did not answer in time"));
      }, this.#answerWithin);
      const settle = <Value>(then: (value: Value) => void) => (value: Value) => {
        clearTimeout(late);
        waiters.delete(name);
        then(value);
      };
      waiters.set(name, { resolve: settle(resolve) as Waiter["resolve"], reject: settle(reject) });
      this.#send(message);
    });
  }

  #send(message: object): void {
    this.#child?.stdin.write(`${JSON.stringify(message)}\n`);
  }

  async #read(child: ChildProcessWithoutNullStreams): Promise<void> {
    try {
      for await (const message of objects(child.stdout, (reason) => this.#log("listener.bad-line", { reason }))) this.#take(message);
    } catch (error) {
      this.#log("listener.read-failed", { why: why(error) });
      child.kill();
    }
  }

  #take(message: Record<string, unknown>): void {
    const name = text(message["name"]);
    switch (message["type"]) {
      case "ready":
        this.#ready = true;
        this.#tries = 0;
        this.#log("listener.ready", { scaleSet: name });
        return;
      case "demand":
        if (Number.isInteger(message["assigned"])) this.#events.demand(message["assigned"] as number);
        return;
      case "runner":
        this.#runners.get(name)?.resolve(text(message["jit"]) as never);
        return;
      case "runner_failed":
        this.#runners.get(name)?.reject(new Error(text(message["error"]) || "no reason given"));
        return;
      case "runner_removed":
        this.#removals.get(name)?.resolve((message["removed"] === true) as never);
        return;
      case "job_started":
        this.#events.started(name, {
          jobId: text(message["jobId"]),
          repository: text(message["repository"]),
          runId: text(message["runId"]),
          job: text(message["job"]),
        });
        return;
      case "job_completed":
        this.#events.completed(name, text(message["result"]));
        return;
      default:
        this.#log("listener.unknown", { type: text(message["type"]) });
    }
  }

  #ended(how: string): void {
    this.#child = undefined;
    this.#ready = false;
    for (const waiter of [...this.#runners.values(), ...this.#removals.values()]) waiter.reject(new Error("the listener ended"));
    if (this.#stopped) return;
    const wait = Math.min(this.#firstWait * 2 ** this.#tries, 60_000);
    this.#tries += 1;
    this.#log("listener.ended", { how, againInMs: wait });
    this.#retry = setTimeout(() => this.start(), wait);
  }
}
