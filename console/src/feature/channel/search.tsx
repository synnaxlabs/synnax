// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Arc, Channel as PChannel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  ContextMenu as ChannelContextMenu,
  type MenuItemKey,
} from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { Code } from "@/platform/code";
import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Channel />;

const useChannel = (item: resource.Resource): channel.Channel | undefined =>
  PChannel.useResult({ key: Number(item.id.key) }).data;

/**
 * Enter plots the channel, or logs one that only a log shows, in the plot or log that
 * has focus when it fits. Cmd+Enter always makes a new one.
 */
const useActions = (item: resource.Resource): Palette.Action[] => {
  const ch = useChannel(item);
  const focused = Panel.useFocusedResource();
  const open = Open.use();
  const editCalculation = Channel.useCalculatedModal();
  const rename = Search.useRenameAction(item, PChannel.useRename(), "Channel", Number);
  const canUpdate = Access.useUpdateGranted(item.id);
  const log = ch != null && Open.opensInLog(ch.payload);
  const noun = log ? "log" : "plot";
  const fits = focused?.type === (log ? "log" : "lineplot");
  const enter: Palette.Action = {
    slot: "enter",
    label: fits ? `Add to ${noun}` : log ? "Log" : "Plot",
    onClick: () => open(item),
  };
  const beside: Palette.Action = {
    slot: "beside",
    label: `New ${noun}`,
    onClick: () => open(item, { newView: true }),
  };
  if (ch == null || !canUpdate) return [enter, beside];
  if (channel.isCalculated(ch.payload))
    return [
      enter,
      beside,
      {
        slot: "rename",
        label: "Edit calculation",
        onClick: () => editCalculation({ channelKey: ch.key }),
      },
    ];
  if (rename == null || ch.builtin) return [enter, beside];
  return [enter, beside, rename];
};

// Results mix kinds, so the icon says channel and the text says which channel.
const Content = ({ item, ...rest }: Search.ContentProps): ReactElement => {
  const ch = useChannel(item);
  const kind = ch == null ? null : PChannel.resolveKindName(ch.payload);
  return (
    <Search.Row
      {...rest}
      name={item.name}
      icon={ICON}
      folder={ch == null ? null : <PChannel.Folder channel={ch} />}
      description={ch?.description}
    >
      {kind != null && (
        <Text.Text level="small" color={9}>
          {kind}
        </Text.Text>
      )}
      {ch != null && (
        <Text.Text level="small" variant="code" color={9}>
          {ch.dataType.toString()}
        </Text.Text>
      )}
    </Search.Row>
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const ch = useChannel(item);
  const index = PChannel.useResult(
    ch == null || ch.index === 0 || ch.isIndex ? null : { key: ch.index },
  ).data;
  const actions = useActions(item);
  const term = Palette.useTerm();
  return (
    <>
      <Search.Detail
        icon={ICON}
        title={item.name}
        aside={
          ch == null ? undefined : (PChannel.resolveKindName(ch.payload) ?? "Data")
        }
      >
        {ch != null && (
          <Search.Fields
            fields={[
              {
                value:
                  ch.description === "" ? null : (
                    <Text.Text
                      level="small"
                      color={10}
                      highlight={term}
                      lineClamp={3}
                      className={CSS.BE("palette", "pane-description")}
                    >
                      {ch.description}
                    </Text.Text>
                  ),
              },
              { value: index == null ? null : `Indexed by ${index.name}` },
              {
                value: channel.isCalculated(ch.payload) ? (
                  <Code.Preview code={ch.expression} language={Arc.NAME} />
                ) : null,
              },
            ]}
          />
        )}
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: MenuItemKey[] = ["openCalculated"];

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <ChannelContextMenu
      keys={[Number(item.id.key)]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={REPLACED_ITEMS}
    />
  );
};

const ListItem = Search.createListItem({
  useOnSelect: Open.use,
  Content,
  Pane,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { channel: ListItem };
