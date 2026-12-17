// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { udp } from "@/udp";

describe("compareCursors", () => {
  const [low, high] = [uuid.create(), uuid.create()].sort(compare.uuids);
  const record = (key: string, name: string): udp.socket.Socket =>
    udp.socket.socketZ.parse({ key, rack: 1, name, local: { port: 5032 } });

  it("should order names by lower case, then by key", () => {
    const order: udp.socket.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => udp.socket.cursor(r, order));
    positions.sort((a, b) => udp.socket.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should reverse the order and the key tie when descending", () => {
    const order: udp.socket.Order = { field: "name", descending: true };
    const early = udp.socket.cursor(record(low, "a"), order);
    const tie = udp.socket.cursor(record(high, "a"), order);
    const late = udp.socket.cursor(record(low, "b"), order);
    expect(
      [early, late, tie].sort((a, b) => udp.socket.compareCursors(a, b, order)),
    ).toEqual([late, tie, early]);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      udp.socket.cursor(r),
    );
    expect(positions.sort((a, b) => udp.socket.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });

  it("should throw for a position with no name", () => {
    const order: udp.socket.Order = { field: "name", descending: false };
    expect(() =>
      udp.socket.compareCursors({ key: low }, { key: high, name: "a" }, order),
    ).toThrow("a cursor has no name");
  });
});
