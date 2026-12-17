// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { port } from "@/schematic/port";
import type { Diagram } from "@/vis/diagram";

const PIPES: port.Pipe[] = [
  { key: "p", source: { node: "a", param: "2" }, target: { node: "b", param: "1" } },
];

/** PORTS are the handles of b. Handles 1 and 3 meet pipes at one point. */
const PORTS: Diagram.Port[] = [
  { param: "1", position: { x: 0, y: 10 }, orientation: "left" },
  { param: "2", position: { x: 20, y: 10 }, orientation: "right" },
  { param: "3", position: { x: 0, y: 10 }, orientation: "left" },
];

describe("keysAt", () => {
  it("should return every handle at the point of a handle", () => {
    expect(port.keysAt(PORTS, "3")).toEqual(["1", "3"]);
  });

  it("should return a handle alone at its point", () => {
    expect(port.keysAt(PORTS, "2")).toEqual(["2"]);
  });

  it("should return a handle the ports do not list", () => {
    expect(port.keysAt(PORTS, "9")).toEqual(["9"]);
  });
});

describe("endsAt", () => {
  it("should find the end of a pipe on another handle at the same point", () => {
    expect(port.endsAt(PIPES, { node: "b", param: "3" }, PORTS)).toEqual([
      { pipe: PIPES[0], end: "target" },
    ]);
  });

  it("should find no end at a free point", () => {
    expect(port.endsAt(PIPES, { node: "b", param: "2" }, PORTS)).toEqual([]);
  });
});

describe("free", () => {
  it("should take a handle no pipe holds", () => {
    expect(port.free(PIPES, "c", { node: "b", param: "2" }, PORTS)).toBe(true);
  });

  it("should refuse a handle that holds a pipe", () => {
    expect(port.free(PIPES, "c", { node: "b", param: "1" }, PORTS)).toBe(false);
  });

  it("should refuse a handle at the point of a handle that holds a pipe", () => {
    expect(port.free(PIPES, "c", { node: "b", param: "3" }, PORTS)).toBe(false);
  });

  it("should refuse a handle on the symbol the pipe leaves", () => {
    expect(port.free(PIPES, "b", { node: "b", param: "2" }, PORTS)).toBe(false);
  });

  it("should take the handle of a pipe whose end moves", () => {
    expect(port.free(PIPES, "a", { node: "b", param: "1" }, PORTS, "p")).toBe(true);
  });
});
