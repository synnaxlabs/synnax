// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { project } from "@/project";
import { describeCompareCursors } from "@/testutil";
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

describeCompareCursors(websocket.server, record);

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
