// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Diagram, Schematic as Base, Viewport } from "@synnaxlabs/pluto";

import { Selectable } from "@/feature/schematic/Selectable";
import { Panel } from "@/platform/panel";
import type { Selector } from "@/platform/selector";
import { Session } from "@/session";

export * from "@/feature/schematic/commands";
export * from "@/feature/schematic/ContextMenu";
export * from "@/feature/schematic/link";
export * from "@/feature/schematic/search";
export * from "@/feature/schematic/symbol";
export * from "@/feature/schematic/tree";
export * from "@/platform/schematic/external";

const TAB_TYPE = schematic.TYPE_RESOURCE_ID.type;

export const SELECTABLES: Selector.Selectable[] = [Selectable];

const TAB = {
  title: "Schematic",
  Content: Panel.lazyComponent(
    () => import("@/feature/schematic/Schematic"),
    "Schematic",
  ),
  Toolbar: Panel.lazyComponent(
    () => import("@/feature/schematic/toolbar/Toolbar"),
    "Toolbar",
  ),
  Icon: Icon.Schematic,
  iconKey: "schematic",
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Name: Panel.createEditableTabName(
    { useEnsure: Base.useEnsure, useName: Base.useName, useRename: Base.useRename },
    <Icon.Schematic />,
  ),
  restore: async ({ client, project, resource }) => {
    const corpse = query.requireCorpse(
      client.schematics.watch(resource.key).getCached(),
    );
    // A record of a project comes back in the open project, as its group may be gone. A
    // global one stays global.
    await client.schematics.create(
      {
        ...corpse,
        project: corpse.project == null ? undefined : project,
        group: undefined,
      },
      { renameIfTaken: true },
    );
  },
  retrieveProject: async ({ client, key }) =>
    (await client.schematics.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
  gestures: ({ state, client, key }) =>
    Diagram.describeGestures({
      gestures:
        Viewport.DEFAULT_GESTURES[Session.Schematic.selectViewportMode({ state, key })],
      editable:
        Session.Schematic.selectEditable({ state, key }) &&
        Access.updateGranted({ client, id: schematic.resourceID(key) }),
    }),
} satisfies Panel.Tab;

export const TABS = {
  [TAB_TYPE]: TAB,
} satisfies Panel.Tabs;
