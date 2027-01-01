// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** One event of a Chrome trace, in the JSON trace event format. */
export interface TraceEvent {
  name: string;
  cat?: string;
  /** The phase: "X" for a complete event, "M" for metadata, "I" for an instant. */
  ph: string;
  pid: number;
  tid: number;
  /** The start, in microseconds. */
  ts: number;
  /** The wall time of a complete event, in microseconds. */
  dur?: number;
  /** The thread time of a complete event, in microseconds. Chrome leaves out a zero. */
  tdur?: number;
  args?: { name?: string };
}

/** The trace categories that {@link workerCPU} reads. */
export const TRACE_CATEGORIES = ["toplevel", "blink.user_timing"];

const MARK_CATEGORY = "blink.user_timing";
const WORKER_THREAD = /^DedicatedWorker/;

/**
 * Reads the CPU time of the page's worker thread between the two user timing marks
 * named `mark`. It sums the thread time of the top-level tasks of the thread. A task
 * that crosses a mark counts by the share of its wall time inside the marks.
 * @returns the CPU time in milliseconds.
 * @throws if the trace does not hold exactly two marks, if tasks between the marks ran
 * on no worker thread or on more than one, or if no task has a thread time.
 */
export const workerCPU = (events: TraceEvent[], mark: string): number => {
  const marks = events.filter((e) => e.name === mark && e.cat === MARK_CATEGORY);
  if (marks.length !== 2)
    throw new Error(`the trace holds ${marks.length} marks named ${mark}, not 2`);
  const [start, end] = marks.map((e) => e.ts).sort((a, b) => a - b);
  const { pid } = marks[0];
  const workers = new Set(
    events
      .filter(
        (e) =>
          e.ph === "M" &&
          e.name === "thread_name" &&
          e.pid === pid &&
          WORKER_THREAD.test(e.args?.name ?? ""),
      )
      .map((e) => e.tid),
  );
  const tasks = events
    .filter(
      (e) =>
        e.ph === "X" &&
        e.pid === pid &&
        workers.has(e.tid) &&
        e.ts < end &&
        e.ts + (e.dur ?? 0) > start,
    )
    // A task comes before the tasks it holds.
    .sort((a, b) => a.ts - b.ts || (b.dur ?? 0) - (a.dur ?? 0));
  const threads = new Set(tasks.map((e) => e.tid)).size;
  if (threads !== 1)
    throw new Error(`tasks between the marks ran on ${threads} worker threads, not 1`);
  // A host with no thread clock gives no task a thread time.
  if (tasks.every((e) => e.tdur == null))
    throw new Error("the worker tasks between the marks have no thread time");
  let busy = 0;
  let topEnd = -Infinity;
  for (const task of tasks) {
    const dur = task.dur ?? 0;
    if (task.ts + dur <= topEnd) continue;
    topEnd = task.ts + dur;
    const inside = Math.min(task.ts + dur, end) - Math.max(task.ts, start);
    if (dur > 0) busy += ((task.tdur ?? 0) * inside) / dur;
  }
  return busy / 1000;
};
