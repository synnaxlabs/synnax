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
import { project } from "@/project";
import { websocket } from "@/websocket";

const LINES = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

const record = (
  key: string,
  name: string,
  place: { group?: string; project?: string } = {},
): websocket.server.Server =>
  websocket.server.serverZ.parse({
    key,
    rack: 1,
    name,
    address: { host: "feed.example.com" },
    ...place,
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
    const server = record(key, "feed", { group: g });
    expect(websocket.server.matches(LINES, server, { groups: [g] })).toBe(true);
    expect(websocket.server.matches(LINES, server, { grouped: false })).toBe(false);
  });

  it("should match a server with no group as ungrouped", () => {
    expect(
      websocket.server.matches(LINES, record(key, "feed"), { grouped: false }),
    ).toBe(true);
  });

  it("should match a server by its project", () => {
    const p = uuid.create();
    const server = record(key, "feed", { project: p });
    expect(websocket.server.matches(LINES, server, { projects: [p] })).toBe(true);
    expect(websocket.server.matches(LINES, server, { projects: [g] })).toBe(false);
  });
});
