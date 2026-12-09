// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { assert, describe, expect, it, vi } from "vitest";

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const EXT = { TIME_ELAPSED_EXT: 101, GPU_DISJOINT_EXT: 102 };
const { QUERY_RESULT, QUERY_RESULT_AVAILABLE } = canvasTest.GL_ENUMS;

const create = () => {
  const gpu = { available: false, disjoint: false, ns: 2e6 };
  const { gl, calls } = canvasTest.createGL({
    getExtension: () => EXT,
    createQuery: () => ({}),
    getParameter: (p) => p === EXT.GPU_DISJOINT_EXT && gpu.disjoint,
    getQueryParameter: (_, p) => {
      if (p === QUERY_RESULT_AVAILABLE) return gpu.available;
      if (p === QUERY_RESULT) return gpu.ns;
      return undefined;
    },
  });
  const timer = render.GPUTimer.create(gl);
  assert(timer != null);
  const count = (op: string) => calls.filter((c) => c.op === op).length;
  const frames = (n: number, from = 0) => {
    for (let f = from; f < from + n; f++) if (timer.begin(f)) timer.end();
  };
  return { timer, gpu, calls, count, frames };
};

describe("render.GPUTimer", () => {
  it("should not be created without the timer query extension", () => {
    const { gl, calls } = canvasTest.createGL();
    expect(render.GPUTimer.create(gl)).toBeNull();
    expect(calls.map((c) => c.op)).toEqual(["getExtension"]);
  });

  it("should begin one query in each 60 frames", () => {
    const t = create();
    t.frames(120);
    expect(t.count("beginQuery")).toBe(2);
    expect(t.count("endQuery")).toBe(2);
  });

  it("should time the first frame", () => {
    const t = create();
    expect(t.timer.begin(0)).toBe(true);
    expect(t.timer.begin(1)).toBe(false);
  });

  it("should read a result only once it is available", () => {
    const t = create();
    t.frames(1, 7);
    const report = vi.fn();
    t.timer.poll(report);
    expect(report).not.toHaveBeenCalled();
    expect(t.calls.filter((c) => c.args[1] === QUERY_RESULT)).toHaveLength(0);
    t.gpu.available = true;
    t.timer.poll(report);
    expect(report).toHaveBeenCalledExactlyOnceWith(7, 2);
    expect(t.count("deleteQuery")).toBe(1);
  });

  it("should drop every waiting result after a disjoint operation", () => {
    const t = create();
    t.frames(120);
    t.gpu.disjoint = true;
    const report = vi.fn();
    t.timer.poll(report);
    expect(t.count("deleteQuery")).toBe(2);
    t.gpu.disjoint = false;
    t.gpu.available = true;
    t.timer.poll(report);
    expect(report).not.toHaveBeenCalled();
  });

  it("should keep at most four queries waiting for a result", () => {
    const t = create();
    t.frames(600);
    expect(t.count("beginQuery")).toBe(4);
    t.gpu.available = true;
    t.timer.poll(vi.fn());
    t.frames(60, 600);
    expect(t.count("beginQuery")).toBe(5);
  });

  it("should delete every query, the one in progress included", () => {
    const t = create();
    t.frames(60);
    expect(t.timer.begin(60)).toBe(true);
    t.timer.delete();
    expect(t.count("endQuery")).toBe(2);
    expect(t.count("deleteQuery")).toBe(2);
  });
});
