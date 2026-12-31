// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  DataType,
  icd,
  lineplot,
  log,
  type project,
  ranger,
  type resource,
  schematic,
  table,
  task,
  video,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Panel } from "@/app/panel";
import { Panel as PlatformPanel } from "@/platform/panel";

interface Case {
  id: resource.ID;
  icon: string;
}

const client = createTestClient();

interface OwnedCase {
  type: resource.Type;
  create: (record: { name: string; project: project.Key }) => Promise<{ key: string }>;
}

const OWNED: OwnedCase[] = [
  { type: "lineplot", create: async (r) => await client.linePlots.create(r) },
  { type: "schematic", create: async (r) => await client.schematics.create(r) },
  { type: "table", create: async (r) => await client.tables.create(r) },
  { type: "log", create: async (r) => await client.logs.create(r) },
  { type: "video", create: async (r) => await client.videos.create(r) },
  { type: "icd", create: async (r) => await client.icds.create(r) },
  {
    type: "arc",
    create: async (r) =>
      await client.arcs.create({ ...r, type: "automation", source: { mode: "text" } }),
  },
  {
    type: "task",
    create: async (r) =>
      await client.tasks.create({ ...r, type: "modbus_read", config: {} }),
  },
  {
    type: "channel",
    create: async (r) => {
      const { key } = await client.channels.create({
        ...r,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      return { key: String(key) };
    },
  },
];

const CASES: Case[] = [
  { id: lineplot.TYPE_RESOURCE_ID, icon: "line-plot" },
  { id: schematic.TYPE_RESOURCE_ID, icon: "schematic" },
  { id: table.TYPE_RESOURCE_ID, icon: "table" },
  { id: log.TYPE_RESOURCE_ID, icon: "log" },
  { id: video.TYPE_RESOURCE_ID, icon: "video" },
  { id: task.TYPE_RESOURCE_ID, icon: "task" },
  { id: arc.TYPE_RESOURCE_ID, icon: "arc" },
  { id: ranger.TYPE_RESOURCE_ID, icon: "range" },
  { id: icd.TYPE_RESOURCE_ID, icon: "library" },
];

describe("Panel.Context", () => {
  it.each(CASES)(
    "should give a panel for a $id.type the $icon icon",
    ({ id, icon }) => {
      const { result } = renderHook(() => PlatformPanel.useGetIconKey(), {
        wrapper: Panel.Context,
      });
      const key = result.current({
        variant: "resource",
        key: uuid.create(),
        resource: id,
      });
      expect(key).toEqual(icon);
      expect(Icon.getPickable(icon)).toBeDefined();
    },
  );

  it.each(OWNED)(
    "should retrieve the project that holds a $type",
    async ({ type, create }) => {
      const { result } = renderHook(() => PlatformPanel.useGetRetrieveProject(), {
        wrapper: Panel.Context,
      });
      const { key: project } = await client.projects.create({
        name: uniqueName("project"),
      });
      const { key } = await create({ name: uniqueName("record"), project });
      const retrieveProject = result.current(type);
      if (retrieveProject == null) throw new Error(`no project lookup for a ${type}`);
      expect(await retrieveProject({ client, key })).toEqual(project);
    },
  );
});
