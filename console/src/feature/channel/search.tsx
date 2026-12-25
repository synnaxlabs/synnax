// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Arc, Calculation, Channel as PChannel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  ContextMenu as ChannelContextMenu,
  type MenuItemKey,
} from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Preview } from "@/feature/channel/Preview";
import { Channel } from "@/platform/channel";
import { ChannelView } from "@/platform/channel-view";
import { Code } from "@/platform/code";
import { Impact } from "@/platform/impact";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Channel />;

const useChannel = (item: resource.Resource): channel.Channel | undefined =>
  PChannel.useResult({ key: Number(item.id.key) }).data;

const VIEW_LABELS: Record<ChannelView.View, string> = {
  plot: "Plot",
  log: "Log",
  video: "Video",
};

/**
 * Enter adds the channel to a focused log the user can edit, or to a focused plot that
 * fits it. Otherwise Enter opens it in a new view, as Cmd+Enter always does, and as
 * both do for a video channel.
 */
const useActions = (item: resource.Resource): Palette.Action[] => {
  const ch = useChannel(item);
  const focused = Panel.useFocusedResource();
  const open = Open.use();
  const editCalculation = Channel.useCalculatedModal();
  const plan = Impact.useDialog();
  const planRename: Search.Rename<channel.Key> = {
    update: ({ key, name }) =>
      void plan({ change: impact.renameChannel(key, name), names: [item.name] }),
  };
  const rename = Search.useRenameAction(item, planRename, "Channel", Number);
  const canUpdate = Access.useUpdateGranted(item.id);
  const focusedEditable = Access.useUpdateGranted(focused ?? item.id);
  const view = ch == null ? "plot" : ChannelView.of(ch.payload);
  let target: ChannelView.View | undefined;
  if (view !== "video" && focused?.type === "log" && focusedEditable) target = "log";
  else if (view === "plot" && focused?.type === "lineplot") target = "plot";
  const enter: Palette.Action = {
    slot: "enter",
    label: target != null ? `Add to ${target}` : VIEW_LABELS[view],
    onClick: () => open(item),
  };
  const beside: Palette.Action = {
    slot: "beside",
    label: `New ${view}`,
    onClick: () => open(item, { newView: true }),
  };
  if (ch == null || !canUpdate) return [enter, beside];
  if (channel.isCalculationReadable(ch.payload))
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
  const calculationKey = ch?.payload.calculation;
  const calculation = Calculation.useResult(
    calculationKey == null ? null : { key: calculationKey },
  ).data;
  const actions = useActions(item);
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
                    <Search.Description>{ch.description}</Search.Description>
                  ),
              },
              {
                value:
                  calculation == null ? null : (
                    <Code.Preview code={calculation.expression} language={Arc.NAME} />
                  ),
              },
            ]}
          />
        )}
        {ch != null && ChannelView.of(ch.payload) === "plot" && (
          <Preview channel={ch.key} />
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
