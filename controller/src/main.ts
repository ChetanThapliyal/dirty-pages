import { connect } from "virtax";
import { Listener } from "./listener.ts";
import { log, why } from "./log.ts";
import { Pool, type Limits } from "./pool.ts";
import { Splits } from "./split.ts";
import { Vms } from "./vms.ts";

function whole(name: string, otherwise: number): number {
  const given = process.env[name];
  if (given === undefined || given === "") return otherwise;
  const value = Number(given);
  if (!Number.isInteger(value) || value < 1) throw new Error(`${name} must be a whole number of at least 1`);
  return value;
}

async function main(): Promise<void> {
  const client = await connect();
  const vms = new Vms(client, log);

  if (process.argv[2] === "clean") {
    log("clean.done", { removed: await vms.sweep(() => new Set(), () => new Set()) });
    await client.close();
    return;
  }

  const limits: Limits = {
    max: whole("DP_MAX_JOBS", 2),
    idleMs: whole("DP_IDLE_SECONDS", 60) * 1000,
    jobMs: whole("DP_JOB_MINUTES", 360) * 60_000,
    endMs: 30_000,
    retryMs: 1000,
  };
  await vms.template(); // says at once when there is none
  const splits = new Splits(vms, { copies: whole("DP_MAX_COPIES", 4), frozenMs: 5 * 60_000, thawAgainMs: 100 }, log);
  const listener: Listener = new Listener({
    command: [process.env["DP_LISTENER"] || "listener"],
    max: limits.max,
    log,
    events: {
      demand: (assigned) => pool.demand(assigned),
      started: (name, job) => pool.started(name, job),
      completed: (name, result) => pool.completed(name, result),
    },
  });
  const pool = new Pool(vms, splits, listener, limits, log, () => {
    log("failed", { why: "another controller works with these VMs: this one stops" });
    process.exit(3); // scripts/controller.service does not start it again after this
  });
  await pool.recover();
  listener.start();
  pool.open();

  const sweeping = setInterval(() => void pool.sweep().catch((error) => log("sweep.failed", { why: why(error) })), 5 * 60_000);
  const stop = async (signal: string) => {
    log("stopping", { signal, jobsLeftRunning: pool.names.size });
    clearInterval(sweeping);
    pool.close();
    await Promise.all([listener.stop(), splits.close()]);
    process.exit(0);
  };
  process.once("SIGTERM", (signal) => void stop(signal));
  process.once("SIGINT", (signal) => void stop(signal));
}

main().catch((error) => {
  log("failed", { why: why(error) });
  process.exit(1);
});
