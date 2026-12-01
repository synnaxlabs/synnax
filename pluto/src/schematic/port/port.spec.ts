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

const PIPES: port.Pipe[] = [
  { key: "p", source: { node: "a", param: "2" }, target: { node: "b", param: "1" } },
];

describe("free", () => {
  it("should take a handle no pipe holds", () => {
    expect(port.free(PIPES, "c", { node: "b", param: "2" })).toBe(true);
  });

  it("should refuse a handle that holds a pipe", () => {
    expect(port.free(PIPES, "c", { node: "b", param: "1" })).toBe(false);
  });

  it("should refuse a handle on the symbol the pipe leaves", () => {
    expect(port.free(PIPES, "b", { node: "b", param: "2" })).toBe(false);
  });

  it("should take the handle of a pipe whose end moves", () => {
    expect(port.free(PIPES, "a", { node: "b", param: "1" }, "p")).toBe(true);
  });
});
