// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, log, resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Color, Log } from "@synnaxlabs/pluto";
import type { color } from "@synnaxlabs/x";
import { type ReactElement, Suspense } from "react";

import { ContextMenu as LogContextMenu } from "@/feature/log/ContextMenu";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Log />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(item, Log.useRename(), "Log", String);
  return [enter, beside, rename].filter((a) => a != null);
};

const Fields = ({ logKey }: { logKey: log.Key }): ReactElement => {
  const { channels, project } = Log.use({ key: logKey });
  const resolve = Color.useResolve();
  const colors = new Map<channel.Key, color.Color | undefined>(
    channels.map((c) => [c.channel, resolve(c.color)]),
  );
  return (
    <Search.Fields
      fields={[
        {
          value:
            channels.length > 0 ? (
              <Search.ChannelList
                keys={channels.map((c) => c.channel)}
                colors={colors}
              />
            ) : (
              <Search.Entry icon={<Icon.Channel />}>No channels</Search.Entry>
            ),
        },
        {
          value: project != null ? <Search.ProjectName projectKey={project} /> : null,
        },
      ]}
    />
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <>
      <Search.Detail icon={ICON} title={item.name} aside="Log">
        <Suspense fallback={null}>
          <Fields logKey={item.id.key} />
        </Suspense>
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <LogContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
    />
  );
};

const ListItem = Search.createListItem({ icon: ICON, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { log: ListItem };
