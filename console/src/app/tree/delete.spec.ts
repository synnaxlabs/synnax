// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnknownAction } from "@reduxjs/toolkit";
import { NotFoundError, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Arc } from "@/feature/arc";
import { LinePlot } from "@/feature/lineplot";
import { Log } from "@/feature/log";
import { Schematic } from "@/feature/schematic";
import { Table } from "@/feature/table";
import { Video } from "@/feature/video";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";
import { createTestStore } from "@/testutil";

const client = createTestClient();

interface Case {
  type: string;
  item: Tree.Item;
  create: (client: Client) => Promise<string>;
  retrieve: (client: Client, key: string) => Promise<unknown>;
  /** Removes the window state of a type that keeps any. */
  remove?: (payload: { keys: string[] }) => UnknownAction;
}

const createProject = async (): Promise<string> =>
  (await client.projects.create({ name: uniqueName("project") })).key;

const CASES: Case[] = [
  {
    type: "schematic",
    item: Schematic.TREE_ITEMS.schematic,
    create: async (c) =>
      (
        await c.schematics.create({
          project: await createProject(),
          name: uniqueName("s"),
        })
      ).key,
    retrieve: async (c, key) => await c.schematics.retrieve(key),
    remove: Session.Schematic.remove,
  },
  {
    type: "lineplot",
    item: LinePlot.TREE_ITEMS.lineplot,
    create: async (c) =>
      (
        await c.linePlots.create({
          project: await createProject(),
          name: uniqueName("p"),
        })
      ).key,
    retrieve: async (c, key) => await c.linePlots.retrieve(key),
    remove: Session.LinePlot.remove,
  },
  {
    type: "log",
    item: Log.TREE_ITEMS.log,
    create: async (c) =>
      (await c.logs.create({ project: await createProject(), name: uniqueName("l") }))
        .key,
    retrieve: async (c, key) => await c.logs.retrieve(key),
    remove: Session.Log.remove,
  },
  {
    type: "table",
    item: Table.TREE_ITEMS.table,
    create: async (c) =>
      (await c.tables.create({ project: await createProject(), name: uniqueName("t") }))
        .key,
    retrieve: async (c, key) => await c.tables.retrieve(key),
    remove: Session.Table.remove,
  },
  {
    type: "arc",
    item: Arc.TREE_ITEMS.arc,
    create: async (c) =>
      (
        await c.arcs.create({
          name: uniqueName("arc"),
          type: "module",
          source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
        })
      ).key,
    retrieve: async (c, key) => await c.arcs.retrieve(key),
  },
  {
    type: "video",
    item: Video.TREE_ITEMS.video,
    create: async (c) =>
      (await c.videos.create({ project: await createProject(), name: uniqueName("v") }))
        .key,
    retrieve: async (c, key) => await c.videos.retrieve(key),
  },
];

describe("tree item delete", () => {
  describe.each(CASES)("$type", ({ item, create, retrieve, remove }) => {
    it("should delete the resource and any window state", async () => {
      const key = await create(client);
      const store = await createTestStore();
      const dispatched: unknown[] = [];
      const observed: Session.Store = {
        ...store,
        dispatch: (action) => {
          dispatched.push(action);
          return store.dispatch(action);
        },
      };
      assertDefined(item.delete);
      await item.delete({ client, store: observed, keys: [key] });
      if (remove != null) expect(dispatched).toContainEqual(remove({ keys: [key] }));
      await expect(retrieve(client, key)).rejects.toThrow(NotFoundError);
    });
  });
});
