// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, query } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { LinePlot as Base, Viewport } from "@synnaxlabs/pluto";

import { Selectable } from "@/feature/lineplot/Selectable";
import { Panel } from "@/platform/panel";
import type { Selector } from "@/platform/selector";
import { Session } from "@/session";

export * from "@/feature/lineplot/commands";
export * from "@/feature/lineplot/ContextMenu";
export * from "@/feature/lineplot/link";
export * from "@/feature/lineplot/search";
export * from "@/feature/lineplot/tree";
export * from "@/platform/lineplot/external";

const TAB_TYPE = lineplot.TYPE_RESOURCE_ID.type;

export const SELECTABLES: Selector.Selectable[] = [Selectable];

const TAB = {
  title: "Line plot",
  Content: Panel.lazyComponent(() => import("@/feature/lineplot/LinePlot"), "LinePlot"),
  Toolbar: Panel.lazyComponent(() => import("@/feature/lineplot/toolbar"), "Toolbar"),
  Icon: Icon.LinePlot,
  iconKey: "line-plot",
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Name: Panel.createEditableTabName(
    { useEnsure: Base.useEnsure, useName: Base.useName, useRename: Base.useRename },
    <Icon.LinePlot />,
  ),
  restore: async ({ client, project, resource }) => {
    const corpse = query.requireCorpse(
      client.linePlots.watch(resource.key).getCached(),
    );
    // A record of a project comes back in the open project, as its group may be gone. A
    // global one stays global.
    await client.linePlots.create(
      {
        ...corpse,
        project: corpse.project == null ? undefined : project,
        group: undefined,
      },
      { renameIfTaken: true },
    );
  },
  retrieveProject: async ({ client, key }) =>
    (await client.linePlots.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
  gestures: ({ state, key }) =>
    Viewport.describeGestures(
      Viewport.DEFAULT_GESTURES[Session.LinePlot.selectViewportMode({ state, key })],
    ),
} satisfies Panel.Tab;

export const TABS = {
  [TAB_TYPE]: TAB,
} satisfies Panel.Tabs;
