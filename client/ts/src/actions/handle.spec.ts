// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { Synnax } from "@/index";
import { createTestClient } from "@/testutil";

interface Records {
  dispatch(
    key: string,
    action: { type: "set"; set: { path: string[]; value: string; guards: [] } },
  ): Promise<unknown>;
  retrieve(key: string): Promise<{ handle: string }>;
}

const client = createTestClient();

const unique = (): string => `h_${id.create().toLowerCase()}`;

const CASES: [string, (c: Synnax) => Records, () => Promise<{ key: string }>][] = [
  [
    "Arc directory",
    (c) => c.arcs.directories,
    async () => {
      const { key: parent } = await client.arcs.directories.retrieveRoot();
      return await client.arcs.directories.create({ name: unique(), parent });
    },
  ],
  [
    "color",
    (c) => c.colors,
    async () => await client.colors.create({ name: unique(), light: "#FF0000" }),
  ],
  [
    "group",
    (c) => c.groups,
    async () => await client.groups.create({ name: unique(), scope: "channel" }),
  ],
  [
    "label",
    (c) => c.labels,
    async () =>
      await client.labels.create({
        name: unique(),
        color: { type: "fixed", value: "#FF0000" },
      }),
  ],
  [
    "project",
    (c) => c.projects,
    async () => await client.projects.create({ name: unique() }),
  ],
  [
    "secret",
    (c) => c.secrets,
    async () =>
      await client.secrets.create({
        name: unique(),
        source: "stored",
        value: "fridge",
      }),
  ],
];

describe("handle dispatch", () => {
  it.each(CASES)("should change the handle of %s", async (_, records, create) => {
    const { key } = await create();
    const handle = unique();
    await records(client).dispatch(key, {
      type: "set",
      set: { path: ["handle"], value: handle, guards: [] },
    });
    expect((await records(client).retrieve(key)).handle).toBe(handle);
    expect((await records(createTestClient()).retrieve(key)).handle).toBe(handle);
  });
});
