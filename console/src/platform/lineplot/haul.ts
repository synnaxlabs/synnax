// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, lineplot, type panel, query, type Synnax } from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Access, Mosaic } from "@synnaxlabs/pluto";

import { ChannelView } from "@/platform/channel-view";
import { useCreateTab } from "@/platform/lineplot/useCreate";

const CREATE_KEY_PREFIX = "lineplot_channels:";

const parseCreateKey = (key: string): channel.Key[] | undefined => {
  if (!key.startsWith(CREATE_KEY_PREFIX)) return undefined;
  const parsed = channel.keyZ
    .array()
    .safeParse(key.slice(CREATE_KEY_PREFIX.length).split(",").map(Number));
  return parsed.success ? parsed.data : undefined;
};

/**
 * Returns the haul items that a drag of the channels carries to open them as one new
 * line plot: a yielding tab-create item, which the layout resolves where a pane takes a
 * new tab. The plot holds only the channels that open in a plot by default. With no
 * such channel, or no grant to create line plots, returns no item. A channel that the
 * cache does not hold counts as one that opens in a plot.
 */
export const createHaulItems = (
  channels: channel.Key[],
  client: Synnax,
): Haul.Item[] => {
  const plotted = channels.filter((key) => {
    const ch = client.channels.watch(key).getCached();
    return !query.isLive(ch) || ChannelView.of(ch) === "plot";
  });
  if (
    plotted.length === 0 ||
    !Access.createGranted({ client, id: lineplot.TYPE_RESOURCE_ID })
  )
    return [];
  const key = `${CREATE_KEY_PREFIX}${plotted.join(",")}`;
  return [Mosaic.createTabCreateHaulItem(key, { yielding: true })];
};

/**
 * Returns a function that resolves the key of a dropped tab-create item from
 * {@link createHaulItems}. It creates the line plot and resolves to its tab. Any
 * other key resolves to undefined.
 */
export const useResolveCreateHaulKey = (): ((
  key: string,
) => Promise<panel.NewTab | undefined> | undefined) => {
  const createTab = useCreateTab();
  return (key) => {
    const channels = parseCreateKey(key);
    if (channels == null) return undefined;
    return createTab({ channels: { y1: channels } });
  };
};
