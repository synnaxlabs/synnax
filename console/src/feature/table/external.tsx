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
import { Table } from "@synnaxlabs/pluto";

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

const useGroup = (key: string) =>
  Table.useResultMultiple({ keys: [key] }).data?.[0]?.group;

const TAB = {
  title: "Table",
  Content: Panel.lazyComponent(() => import("@/feature/table/Table"), "Table"),
  Toolbar: Panel.lazyComponent(() => import("@/feature/table/Toolbar"), "Toolbar"),
  Icon: Icon.Table,
  iconKey: "table",
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Name: Panel.createEditableTabName(
    {
      useEnsure: Table.useEnsure,
      useName: Table.useName,
      useRename: Table.useRename,
      useGroup,
    },
    <Icon.Table />,
  ),
  restore: async ({ client, resource }) => {
    const corpse = query.requireCorpse(client.tables.watch(resource.key).getCached());
    // A restored record comes back outside its group, which may be gone.
    await client.tables.create(
      { ...corpse, group: undefined },
      { renameIfTaken: true },
    );
  },
  retrieveProject: async ({ client, key }) =>
    (await client.tables.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Table.useTombstone }),
} satisfies Panel.Tab;

export const TABS = {
  [TAB_TYPE]: TAB,
} satisfies Panel.Tabs;
