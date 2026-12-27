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
import { type ReactElement, useState } from "react";

import type { Line } from "@/feature/channel/explorer/groups";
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
export const Source = ({ source, highlight }: SourceProps): ReactElement => {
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

// A port, such as "port0/line31". A node ID or a topic is longer.
const SHORT_ADDRESS = 14;

interface PlaceProps
  extends HighlightProps, Pick<Line, "device" | "address" | "disabled"> {
  /** Leaves the device out, for a line under the heading of the device. */
  short: boolean;
}

/** The device and the port of a channel, such as "DAQ left ai0". */
export const Place = ({
  device,
  address,
  disabled,
  short,
  highlight,
}: PlaceProps): ReactElement | null => {
  const items = Tree.useItems();
  const shown = short ? undefined : device;
  if (shown == null && address === "") return null;
  const text = [device?.name, address].filter(Boolean).join(" ");
  return (
    <Tooltip.Dialog>
      <Text.Text level="small">
        {disabled ? `${text}, disabled in its task` : text}
      </Text.Text>
      <span
        className={CSS.cls(
          CSS.B(B),
          CSS.BM(B, "place"),
          disabled && CSS.BM(B, "disabled"),
        )}
      >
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
  channel: channel.Channel;
}

/** How many other records use a channel. It opens the list of them. */
export const Uses = ({ channel: ch }: UsesProps): ReactElement | null => {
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
        itemKey={`channel-explorer-${ch.key}`}
        kind="channel"
        anchor={anchor}
        uses={rest}
        icon={<Icon.UsedBy />}
        label={String}
      />
    </span>
  );
};
