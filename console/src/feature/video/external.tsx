// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, video } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Video as Base } from "@synnaxlabs/pluto";

import { Selectable } from "@/feature/video/Selectable";
import { Panel } from "@/platform/panel";
import type { Selector } from "@/platform/selector";

export * from "@/feature/video/commands";
export * from "@/feature/video/ContextMenu";
export * from "@/feature/video/link";
export * from "@/feature/video/search";
export * from "@/feature/video/tree";
export * from "@/platform/video/external";

const TAB_TYPE = video.TYPE_RESOURCE_ID.type;

export const SELECTABLES: Selector.Selectable[] = [Selectable];

const TAB = {
  title: "Video",
  Content: Panel.lazyComponent(() => import("@/feature/video/Video"), "Video"),
  Toolbar: Panel.lazyComponent(() => import("@/feature/video/Toolbar"), "Toolbar"),
  Icon: Icon.Video,
  iconKey: "video",
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Name: Panel.createEditableTabName(
    { useEnsure: Base.useEnsure, useName: Base.useName, useRename: Base.useRename },
    <Icon.Video />,
  ),
  restore: async ({ client, project, resource }) => {
    const corpse = query.requireCorpse(client.videos.watch(resource.key).getCached());
    // A record of a project comes back in the open project, as its group may be gone. A
    // global one stays global.
    await client.videos.create(
      {
        ...corpse,
        project: corpse.project == null ? undefined : project,
        group: undefined,
      },
      { renameIfTaken: true },
    );
  },
  retrieveProject: async ({ client, key }) =>
    (await client.videos.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
} satisfies Panel.Tab;

export const TABS = {
  [TAB_TYPE]: TAB,
} satisfies Panel.Tabs;
