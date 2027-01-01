// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { type TraceEvent, workerCPU } from "./trace";

const PAGE = 10;
const MAIN = 1;
const WORKER = 2;
const MARK = "bench:trace";

const thread = (tid: number, name: string, pid = PAGE): TraceEvent => ({
  name: "thread_name",
  ph: "M",
  pid,
  tid,
  ts: 0,
  args: { name },
});

const mark = (ts: number): TraceEvent => ({
  name: MARK,
  cat: "blink.user_timing",
  ph: "I",
  pid: PAGE,
  tid: MAIN,
  ts,
});

const task = (
  ts: number,
  dur: number,
  tdur: number | undefined,
  tid = WORKER,
  pid = PAGE,
): TraceEvent => ({
  name: "ThreadControllerImpl::RunTask",
  cat: "toplevel",
  ph: "X",
  pid,
  tid,
  ts,
  dur,
  tdur,
});

const THREADS = [
  thread(MAIN, "CrRendererMain"),
  thread(WORKER, "DedicatedWorker thread"),
];

describe("bench trace", () => {
  describe("workerCPU", () => {
    it("should sum the thread time of the worker's tasks between the marks", () => {
      const events = [
        ...THREADS,
        mark(1_000),
        task(2_000, 1_000, 800),
        task(5_000, 3_000, 2_000),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(2.8);
    });

    it("should leave out the tasks that run inside another task", () => {
      const events = [
        ...THREADS,
        mark(0),
        task(1_000, 4_000, 3_000),
        task(1_000, 1_000, 900),
        task(2_000, 500, 400),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(3);
    });

    it("should leave out a held task that the trace lists before its holder", () => {
      const events = [
        ...THREADS,
        mark(0),
        task(1_000, 1_000, 900),
        task(1_000, 4_000, 3_000),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(3);
    });

    it("should count a task that crosses a mark by its share inside the marks", () => {
      const events = [
        ...THREADS,
        task(0, 2_000, 1_000),
        mark(1_000),
        task(9_000, 2_000, 2_000),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(1.5);
    });

    it("should leave out the tasks before and after the marks", () => {
      const events = [
        ...THREADS,
        task(0, 500, 500),
        mark(1_000),
        task(2_000, 1_000, 1_000),
        mark(10_000),
        task(11_000, 500, 500),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(1);
    });

    it("should leave out the tasks of other threads and other processes", () => {
      const events = [
        ...THREADS,
        thread(WORKER, "DedicatedWorker thread", 20),
        mark(0),
        task(1_000, 1_000, 1_000),
        task(1_000, 1_000, 1_000, MAIN),
        task(1_000, 1_000, 1_000, WORKER, 20),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(1);
    });

    it("should leave out the marks of other names", () => {
      const events = [
        ...THREADS,
        { ...mark(0), name: "other" },
        mark(1_000),
        task(500, 1_000, 1_000),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(0.5);
    });

    it("should throw when the trace does not hold two marks", () => {
      const events = [...THREADS, mark(0), task(1_000, 1_000, 1_000)];
      expect(() => workerCPU(events, MARK)).toThrow(
        "the trace holds 1 marks named bench:trace, not 2",
      );
    });

    it("should throw when no worker task ran between the marks", () => {
      const events = [
        ...THREADS,
        mark(0),
        task(1_000, 1_000, 1_000, MAIN),
        mark(10_000),
      ];
      expect(() => workerCPU(events, MARK)).toThrow(
        "tasks between the marks ran on 0 worker threads, not 1",
      );
    });

    it("should throw when tasks ran on more than one worker thread", () => {
      const events = [
        ...THREADS,
        thread(3, "DedicatedWorker thread"),
        mark(0),
        task(1_000, 1_000, 1_000),
        task(1_000, 1_000, 1_000, 3),
        mark(10_000),
      ];
      expect(() => workerCPU(events, MARK)).toThrow(
        "tasks between the marks ran on 2 worker threads, not 1",
      );
    });

    it("should count a task with no thread time as zero", () => {
      const events = [
        ...THREADS,
        mark(0),
        task(1_000, 1_000, 1_000),
        task(3_000, 2, undefined),
        mark(10_000),
      ];
      expect(workerCPU(events, MARK)).toBeCloseTo(1);
    });

    it("should throw when no task has a thread time", () => {
      const events = [...THREADS, mark(0), task(1_000, 1_000, undefined), mark(10_000)];
      expect(() => workerCPU(events, MARK)).toThrow(
        "the worker tasks between the marks have no thread time",
      );
    });
  });
});
