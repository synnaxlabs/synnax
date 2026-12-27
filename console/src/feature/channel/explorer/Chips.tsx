// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Chips.css";

import type { channel, resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { unique } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import type { Line, Place } from "@/feature/channel/explorer/groups";
import { split } from "@/feature/channel/sources";
import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";
import { UsedBy } from "@/platform/used-by";

const B = "channel-chip";

interface HighlightProps {
  /** The search term, whose words the text marks. */
  highlight?: string;
}

interface SourceProps extends HighlightProps {
  source: resource.Resource;
}

/** The record that feeds a channel or takes its values. A click opens it. */
const Source = ({ source, highlight }: SourceProps): ReactElement => {
  const Item = Tree.useItems()[source.id.type] ?? Tree.DefaultItem;
  return (
    <Item.OnSelect>
      {(open) => (
        <Button.Button
          variant="outlined"
          size="small"
          className={CSS.cls(CSS.B(B), CSS.BM(B, "source"))}
          tooltip={`Open ${source.name}`}
          onClick={(e) => {
            e.stopPropagation();
            open(source);
          }}
          onDoubleClick={stopPropagation}
        >
          {Item.icon(source)}
          <Text.Text el="span" level="small" overflow="fade" highlight={highlight}>
            {source.name}
          </Text.Text>
        </Button.Button>
      )}
    </Item.OnSelect>
  );
};

interface SourcesProps extends HighlightProps, Pick<Line, "places"> {}

/** The records that feed a channel or take its values. Several show as their count. */
export const Sources = ({ places, highlight }: SourcesProps): ReactElement | null => {
  const items = Tree.useItems();
  // The icon of a calculated channel already says what feeds it.
  const sources = unique.by(
    places.flatMap(({ source }) =>
      source == null || source.id.type === "calculation" ? [] : [source],
    ),
    ({ key }) => key,
  );
  const [first] = sources;
  if (first == null) return null;
  if (sources.length === 1) return <Source source={first} highlight={highlight} />;
  const isTask = first.id.type === "task";
  return (
    <Tooltip.Dialog>
      <Text.Text level="small">{sources.map(({ name }) => name).join(", ")}</Text.Text>
      <span className={CSS.cls(CSS.B(B), CSS.BM(B, "source"))}>
        {isTask ? <Icon.Task /> : items[first.id.type]?.icon(first)}
        <Text.Text el="span" level="small" overflow="fade">
          {`${sources.length} ${isTask ? "tasks" : "automations"}`}
        </Text.Text>
      </span>
    </Tooltip.Dialog>
  );
};

// A port, such as "port0/line31". A node ID or a topic is longer.
const SHORT_ADDRESS = 14;

const describe = ({ device, address, disabled }: Place): string => {
  const text = [device?.name, address].filter(Boolean).join(" ");
  return disabled ? `${text}, disabled in its task` : text;
};

interface PlacesProps extends HighlightProps, Pick<Line, "places"> {
  /** Leaves the device out, for a line under the heading of the device. */
  short: boolean;
}

/**
 * The device and the port of a channel, such as "DAQ left ai0". Several ports or
 * devices show as their count.
 */
export const Places = ({
  places,
  short,
  highlight,
}: PlacesProps): ReactElement | null => {
  const items = Tree.useItems();
  const known = unique.by(
    places.filter(({ device, address }) => device != null || address !== ""),
    ({ device, address }) => `${device?.key ?? ""} ${address}`,
  );
  const [first] = known;
  if (first == null) return null;
  const devices = unique.unique(known.map(({ device }) => device?.key));
  const shown = short || devices.length > 1 ? undefined : first.device;
  let { address } = first;
  if (devices.length > 1) address = `${devices.length} devices`;
  else if (known.length > 1) address = `${known.length} ports`;
  if (shown == null && address === "") return null;
  const disabled = places.every(({ disabled }) => disabled);
  return (
    <Tooltip.Dialog>
      <Text.Text level="small">{known.map(describe).join(", ")}</Text.Text>
      <span
        className={CSS.cls(
          CSS.B(B),
          CSS.BM(B, "place"),
          disabled && CSS.BM(B, "disabled"),
        )}
      >
        {devices.length > 1 && <Icon.Device />}
        {shown != null && (
          <>
            {items[shown.id.type]?.icon(shown) ?? <Icon.Device />}
            <Text.Text
              el="span"
              level="small"
              overflow="fade"
              highlight={highlight}
              className={CSS.BE(B, "device")}
            >
              {shown.name}
            </Text.Text>
          </>
        )}
        {address !== "" && (
          <span
            className={CSS.cls(
              CSS.BE(B, "address"),
              address.length > SHORT_ADDRESS && CSS.BEM(B, "address", "long"),
            )}
          >
            <Text.Text
              el="bdi"
              level="small"
              color={11}
              weight={500}
              overflow="nowrap"
              highlight={highlight}
            >
              {address}
            </Text.Text>
          </span>
        )}
      </span>
    </Tooltip.Dialog>
  );
};

interface UsesProps {
  /** The key of the line. */
  itemKey: Line["key"];
  channel: channel.Channel;
}

/** How many other records use a channel. It opens the list of them. */
export const Uses = ({ itemKey, channel: ch }: UsesProps): ReactElement | null => {
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const { rest } = split(ch.uses ?? []);
  if (rest.length === 0) return null;
  return (
    <span
      ref={setAnchor}
      className={CSS.cls(CSS.B(B), CSS.BM(B, "uses"))}
      onClick={stopPropagation}
    >
      <UsedBy.Popover
        itemKey={`channel-explorer-${itemKey}`}
        kind="channel"
        anchor={anchor}
        uses={rest}
        icon={<Icon.UsedBy />}
        label={String}
      />
    </span>
  );
};
