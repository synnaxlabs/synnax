// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/search.css";

import { channel, impact, type resource } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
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
import { useSettled } from "@/feature/channel/useSettled";
import { Channel } from "@/platform/channel";
import { Code } from "@/platform/code";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";
import { UsedBy } from "@/platform/used-by";
import { Session } from "@/session";

const ICON = <Icon.Channel />;

const useChannel = (item: resource.Resource): channel.Channel | undefined =>
  PChannel.useResult({ key: Number(item.id.key) }).data;

const viewOf = (ch?: channel.Channel): Open.View =>
  ch == null ? "plot" : Open.viewOf(ch.payload);

/** Returns the focused view that Enter adds the channel to, if any. */
const useTarget = (item: resource.Resource): Open.View | undefined => {
  const ch = useChannel(item);
  const focused = Panel.useFocusedResource();
  const editable = Access.useUpdateGranted(focused ?? item.id);
  const selected = Session.Project.useSelectOptionalSelected();
  if (!editable || (ch?.project != null && ch.project !== selected)) return undefined;
  return Open.targetOf(viewOf(ch), focused);
};

/**
 * Enter adds the channel to the target, or opens the page of the channel when there is
 * none. Cmd+Enter always creates a view.
 */
const useActions = (item: resource.Resource, target?: Open.View): Palette.Action[] => {
  const ch = useChannel(item);
  const open = Open.use();
  const editCalculation = Channel.useCalculatedModal();
  const plan = Impact.useDialog();
  const planRename: Search.Rename<channel.Key> = {
    updateAsync: async ({ key, name }, opts) => {
      const applied = await plan({
        change: impact.renameChannel(key, name),
        names: [item.name],
        onRefused: opts?.showError,
      });
      return applied != null;
    },
  };
  const rename = Search.useRenameAction(item, planRename, "Channel", Number);
  const canUpdate = Access.useUpdateGranted(item.id);
  const view = viewOf(ch);
  const enter: Palette.Action = {
    slot: "enter",
    label: target != null ? `Add to ${target}` : "Open",
    onClick: () => open(item),
  };
  const beside: Palette.Action = {
    slot: "beside",
    label: `Create ${view}`,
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

interface FactsProps {
  channel: channel.Channel;
}

const Uses = ({ channel: ch }: FactsProps): ReactElement => {
  const { data } = PChannel.useResultMultiple({
    where: { key: { in: [ch.key] } },
    includeUses: true,
  });
  const { calculation } = ch.payload;
  // The code in the pane already says what writes a calculated channel.
  const uses = data?.[0]?.uses?.filter(
    ({ id, direction }) =>
      direction !== "write" || id.type !== "calculation" || id.key !== calculation,
  );
  return <UsedBy.Summary uses={uses ?? []} />;
};

const Facts = ({ channel: ch }: FactsProps): ReactElement => {
  const { calculation: key } = ch.payload;
  const calculation = Calculation.useResult(key == null ? null : { key }).data;
  const folder = PChannel.useFolder(ch);
  const settled = useSettled();
  return (
    <div className={CSS.BE("channel-pane", "facts")}>
      {ch.description !== "" && (
        <Search.Description>{ch.description}</Search.Description>
      )}
      {calculation != null && (
        <Code.Preview code={calculation.expression} language={Arc.NAME} />
      )}
      <Description.List level="small" className={CSS.BE("channel-pane", "list")}>
        {folder != null && (
          <Description.Item>
            <Description.Label>Folder</Description.Label>
            <Description.Value>{folder}</Description.Value>
          </Description.Item>
        )}
        {settled && <Uses channel={ch} />}
      </Description.List>
    </div>
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const ch = useChannel(item);
  const actions = useActions(item, useTarget(item));
  return (
    <>
      <Search.Detail
        icon={ICON}
        title={item.name}
        aside={
          ch == null ? undefined : (
            <>
              {PChannel.resolveKindName(ch.payload)}
              <Text.Text el="span" level="small" variant="code" color={9}>
                {ch.dataType.toString()}
              </Text.Text>
            </>
          )
        }
      >
        {ch != null && (
          <div className={CSS.B("channel-pane")}>
            {Open.viewOf(ch.payload) === "plot" && <Preview channel={ch.key} />}
            <Facts channel={ch} />
          </div>
        )}
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: MenuItemKey[] = ["openCalculated", "plot"];

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const target = useTarget(item);
  const actions = useActions(item, target);
  const ch = useChannel(item);
  const replacedItems = [...REPLACED_ITEMS];
  if (target == null) replacedItems.push("open");
  // Cmd+E edits a calculation, so Rename comes from the channel menu.
  if (ch == null || !channel.isCalculationReadable(ch.payload))
    replacedItems.push("rename");
  return (
    <ChannelContextMenu
      keys={[Number(item.id.key)]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={replacedItems}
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
