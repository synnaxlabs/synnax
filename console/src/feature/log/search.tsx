// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Color, Log } from "@synnaxlabs/pluto";
import type { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/log/ContextMenu";
import { Handle } from "@/platform/handle";
import { Search } from "@/platform/search";

const ICON = <Icon.Log />;

export const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const doc = Log.use({ key: resourceKey });
  const { channels } = doc;
  const values = Color.useValues(channels.map((c) => c.color));
  const colors = new Map<channel.Key, color.Color | undefined>(
    channels.map((c, i) => [c.channel, values[i]]),
  );
  return (
    <Search.Fields
      fields={[
        { value: <Handle.GroupedPath record={doc} /> },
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
      ]}
    />
  );
};

const ListItem = Search.createPanelListItem({
  icon: ICON,
  typeName: "Log",
  useRename: Log.useRename,
  Fields,
  useProject: Log.useProject,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { log: ListItem };
