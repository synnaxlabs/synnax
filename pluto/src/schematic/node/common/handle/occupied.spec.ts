// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Handle } from "@/schematic/node/common/handle";

const end = (node: string, param: string) => ({ node, param });
const TUBE = { width: 10, wall: 1.5 };

describe("Handle.occupiedOf", () => {
  it("should hold each end of a line at its handle", () => {
    const occupied = Handle.occupiedOf([
      { key: "p", source: end("a", "1"), target: end("b", "2"), tube: TUBE },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "p", tube: TUBE });
    expect(occupied.get("b")?.get("2")).toEqual({ key: "p", tube: TUBE });
  });

  it("should hold a wire with no tube", () => {
    const occupied = Handle.occupiedOf([
      { key: "w", source: end("a", "1"), target: end("b", "2") },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "w" });
  });

  it("should keep the widest line where several hold one handle", () => {
    const wide = { width: 14, wall: 1.5 };
    const occupied = Handle.occupiedOf([
      { key: "w", source: end("a", "1"), target: end("b", "1") },
      { key: "wide", source: end("a", "1"), target: end("c", "1"), tube: wide },
      { key: "thin", source: end("a", "1"), target: end("d", "1"), tube: TUBE },
    ]);
    expect(occupied.get("a")?.get("1")).toEqual({ key: "wide", tube: wide });
  });
});
