// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Line.css";

import { channel, impact, status, type view } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Calculation, Channel as PChannel, Telem } from "@synnaxlabs/pluto";
import type { DragEvent, ReactElement } from "react";

import { Places, Sources, Uses } from "@/feature/channel/explorer/Chips";
import {
  channelKeysOf,
  type EntryKey,
  type Line as LineEntry,
} from "@/feature/channel/explorer/groups";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { Panel } from "@/platform/panel";
import { View } from "@/platform/view";

const B = "channel-explorer";

interface KindProps {
  channel: channel.Channel;
}

/** The icon of a channel. Its tooltip names the data type, and a virtual channel. */
const Kind = ({ channel: { payload } }: KindProps): ReactElement => {
  const KindIcon = PChannel.resolveIcon(payload);
  const kind = PChannel.resolveKindName(payload);
  const type = Telem.resolveDataTypeName(payload.dataType);
  return (
    <Tooltip.Dialog location="right">
      <Text.Text level="small">{kind == null ? type : `${type}, ${kind}`}</Text.Text>
      <span className={CSS.BE(B, "icon")}>
        <KindIcon color={10} />
      </span>
    </Tooltip.Dialog>
  );
};

/** Marks a calculated channel, in the place of the source of another channel. */
const Calculated = (): ReactElement => (
  <Tooltip.Dialog location="left">
    <Text.Text level="small">Calculated</Text.Text>
    <span className={CSS.BE(B, "icon")}>
      <Icon.Calculation color={9} aria-label="Calculated" />
    </span>
  </Tooltip.Dialog>
);

/** Shows why the calculation that writes a channel fails. */
const Fault = ({ channel: { payload } }: KindProps): ReactElement | null => {
  const { calculation: key } = payload;
  const { data } = Calculation.useResultStatus(key == null ? null : { key });
  const variant = status.keepVariants(data?.variant, ["error", "warning"]);
  if (variant == null) return null;
  return (
    <Tooltip.Dialog location="left">
      <Status.Summary
        variant={variant}
        message={data?.message}
        description={data?.description}
        hideIcon
        level="small"
        weight={450}
      />
      <Status.Indicator variant={variant} />
    </Tooltip.Dialog>
  );
};

const useRename = ({ key: itemKey, channel: ch }: LineEntry) => {
  const { key, name, builtin } = ch;
  const canRename = Access.useUpdateGranted(channel.resourceID(key));
  const plan = Impact.useDialog();
  const handleError = Status.useErrorHandler();
  if (!canRename || builtin) return undefined;
  return (next: string) =>
    handleError(async () => {
      const change = impact.renameChannel(key, next);
      const applied = await plan({ change, names: [name] });
      if (applied == null) Text.revert(List.itemNameID(itemKey), next);
    }, `Failed to rename ${name}`);
};

/** Drags the line, and every other selected channel when the line is selected. */
const useDrag = ({ key, payload }: channel.Channel) => {
  const { getState } = Select.useContext<EntryKey>();
  const { startDrag, onDragEnd } = Haul.useDrag({ type: PChannel.HAUL_TYPE });
  return {
    draggable: true,
    onDragStart: (event: DragEvent) => {
      const { value } = getState();
      const selected = Array.isArray(value) ? channelKeysOf(value) : [];
      const keys = selected.includes(key) ? selected : [key];
      startDrag({
        event,
        items: keys.map(PChannel.createHaulItem),
        preview: <PChannel.HaulPreview channel={payload} count={keys.length} />,
      });
    },
    onDragEnd: (event: DragEvent) => onDragEnd(event),
  };
};

interface ContentProps {
  line: LineEntry;
  grouping: view.ChannelGrouping;
  item: List.ItemRenderProps<LineEntry["key"]>;
}

const Content = ({ line, grouping, item }: ContentProps): ReactElement => {
  const { key, channel: ch, folder, places } = line;
  const { term } = View.useSearch();
  const highlight = term === "" ? undefined : term;
  const rename = useRename(line);
  const drag = useDrag(ch);
  const openTab = Panel.useOpenTab();
  const canOpenTab = Panel.useCanOpenTab() === true;
  const open = (): void => {
    openTab({ variant: "resource", resource: channel.resourceID(ch.key) });
  };
  return (
    <Select.Item<LineEntry["key"]>
      {...item}
      {...drag}
      role="listitem"
      aria-label={ch.name}
      checkable
      onActivate={canOpenTab ? open : undefined}
      className={CSS.BE(B, "line")}
    >
      <Kind channel={ch} />
      <span className={CSS.BE(B, "title")}>
        <Text.MaybeEditable
          id={List.itemNameID(key)}
          value={ch.name}
          onChange={rename}
          allowDoubleClick={false}
          overflow="fade"
          level="p"
          weight={450}
          className={CSS.BE(B, "name")}
          highlight={highlight}
        />
        {grouping !== "folder" && folder != null && (
          <Text.Text
            el="span"
            level="small"
            color={8}
            overflow="fade"
            highlight={highlight}
            className={CSS.BE(B, "folder")}
          >
            {folder}
          </Text.Text>
        )}
      </span>
      <Fault channel={ch} />
      <Uses itemKey={key} channel={ch} />
      {ch.calculated && <Calculated />}
      {grouping !== "task" && <Sources places={places} highlight={highlight} />}
      <Places places={places} short={grouping === "device"} highlight={highlight} />
      <Channel.Value channel={ch} className={CSS.BE(B, "value")} />
    </Select.Item>
  );
};

interface LineProps extends List.ItemRenderProps<LineEntry["key"]> {
  grouping: view.ChannelGrouping;
}

/** One channel of the list. A click opens its page. */
export const Line = ({ grouping, ...item }: LineProps): ReactElement | null => {
  const line = List.useItem<LineEntry["key"], LineEntry>(item.itemKey);
  if (line == null) return null;
  return <Content line={line} grouping={grouping} item={item} />;
};
