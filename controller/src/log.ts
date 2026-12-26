/** One line per event on standard error, as key=value. Never pass a runner configuration, an environment or a job's output. */
export type Log = (event: string, fields?: Readonly<Record<string, unknown>>) => void;

export const log: Log = (event, fields = {}) => {
  const rest = Object.entries(fields)
    .filter(([, value]) => value !== undefined)
    .map(([key, value]) => ` ${key}=${typeof value === "string" ? JSON.stringify(value) : String(value)}`);
  process.stderr.write(`${new Date().toISOString()} ${event}${rest.join("")}\n`);
};

export const why = (error: unknown): string => (error instanceof Error ? error.message : String(error));
