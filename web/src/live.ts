// The live view of a run: the events that GET /api/runs/{id}/events sends
// while the worker measures it.

import type { Progress, Run } from "./api";
import { finished } from "./format";

export interface LiveHandlers {
  /** run receives the run each time its status changes, and first of all. */
  run(r: Run): void;
  /** progress receives what the worker is doing. */
  progress(p: Progress): void;
  /** lost is called when the stream cannot be opened again. */
  lost(): void;
}

/**
 * follow opens the event stream of a run. The browser reconnects by itself
 * after a cut (the server asks for 5 s); follow closes the stream when the
 * run is over, when the stream is refused, or when signal is aborted.
 */
export function follow(id: number, signal: AbortSignal, on: LiveHandlers): void {
  if (signal.aborted) return;
  const es = new EventSource(`/api/runs/${id}/events`);
  const close = (): void => es.close();
  signal.addEventListener("abort", close, { once: true });

  es.addEventListener("run", (e) => {
    const r = parse<Run>(e);
    if (!r) return;
    on.run(r);
    if (finished(r.status)) {
      close();
      signal.removeEventListener("abort", close);
    }
  });
  es.addEventListener("progress", (e) => {
    const p = parse<Progress>(e);
    if (p) on.progress(p);
  });
  es.addEventListener("error", () => {
    // CONNECTING: the browser retries by itself. CLOSED: the server
    // refused the stream (401, 404, 503): it will not come back.
    if (es.readyState === EventSource.CLOSED && !signal.aborted) on.lost();
  });
}

function parse<T>(e: Event): T | null {
  try {
    return JSON.parse((e as MessageEvent<string>).data) as T;
  } catch {
    return null;
  }
}
