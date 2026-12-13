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

import { group } from "@/group";
import { websocket } from "@/websocket";

const record = (key: string, name: string, g?: string): websocket.server.Server =>
  websocket.server.serverZ.parse({
    key,
    rack: 1,
    name,
    address: { host: "feed.example.com" },
    group: g,
  });

describe("compareCursors", () => {
  const [low, high] = [uuid.create(), uuid.create()].sort(compare.uuids);

  it("should order names by lower case, then by key", () => {
    const order: websocket.server.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => websocket.server.cursor(r, order));
    positions.sort((a, b) => websocket.server.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      websocket.server.cursor(r),
    );
    expect(positions.sort((a, b) => websocket.server.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });
});

describe("matches", () => {
  const key = uuid.create();
  const g = uuid.create();

  it("should match a server by its group", () => {
    const server = record(key, "feed", g);
    expect(websocket.server.matches(group.MEMBER_LINES, server, { groups: [g] })).toBe(
      true,
    );
    expect(
      websocket.server.matches(group.MEMBER_LINES, server, { grouped: false }),
    ).toBe(false);
  });

  it("should match a server with no group as ungrouped", () => {
    expect(
      websocket.server.matches(group.MEMBER_LINES, record(key, "feed"), {
        grouped: false,
      }),
    ).toBe(true);
  });
});
