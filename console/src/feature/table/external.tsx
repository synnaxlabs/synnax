// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Table as Base } from "@synnaxlabs/pluto";

import { Selectable } from "@/feature/table/Selectable";
import { Panel } from "@/platform/panel";
import type { Selector } from "@/platform/selector";

export * from "@/feature/table/commands";
export * from "@/feature/table/ContextMenu";
export * from "@/feature/table/link";
export * from "@/feature/table/search";
export * from "@/feature/table/tree";
export * from "@/platform/table/external";

const TAB_TYPE = table.TYPE_RESOURCE_ID.type;

export const SELECTABLES: Selector.Selectable[] = [Selectable];

const TAB = {
  title: "Table",
  Content: Panel.lazyComponent(() => import("@/feature/table/Table"), "Table"),
  Toolbar: Panel.lazyComponent(() => import("@/feature/table/Toolbar"), "Toolbar"),
  Icon: Icon.Table,
  iconKey: "table",
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Name: Panel.createEditableTabName(
    { useEnsure: Base.useEnsure, useName: Base.useName, useRename: Base.useRename },
    <Icon.Table />,
  ),
  restore: async ({ client, project, resource }) => {
    const corpse = query.requireCorpse(client.tables.watch(resource.key).getCached());
    // A record of a project comes back in the open project, as its group may be gone. A
    // global one stays global.
    await client.tables.create(
      {
        ...corpse,
        project: corpse.project == null ? undefined : project,
        group: undefined,
      },
      { renameIfTaken: true },
    );
  },
  retrieveProject: async ({ client, key }) =>
    (await client.tables.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
} satisfies Panel.Tab;

export const TABS = {
  [TAB_TYPE]: TAB,
} satisfies Panel.Tabs;
