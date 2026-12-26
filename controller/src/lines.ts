const most = 256 * 1024;

/** The JSON objects of a stream, one per line. A line that is no object, or is too long, is reported and skipped. */
export async function* objects(
  stream: AsyncIterable<Uint8Array>,
  bad: (reason: string) => void,
): AsyncGenerator<Record<string, unknown>> {
  const decoder = new TextDecoder();
  let held = "";
  let skipping = false;
  for await (const chunk of stream) {
    const parts = (held + decoder.decode(chunk, { stream: true })).split("\n");
    held = parts.pop()!;
    for (const line of parts) {
      if (skipping) {
        skipping = false;
        continue;
      }
      if (line.trim() === "") continue;
      if (line.length > most) {
        bad("a line is too long");
        continue;
      }
      let value: unknown;
      try {
        value = JSON.parse(line);
      } catch {
        bad("a line is not JSON"); // never the line itself: it may hold a secret
        continue;
      }
      if (typeof value === "object" && value !== null && !Array.isArray(value)) yield value as Record<string, unknown>;
      else bad("a line is not an object");
    }
    if (held.length > most) {
      if (!skipping) bad("a line is too long");
      held = "";
      skipping = true;
    }
  }
}
