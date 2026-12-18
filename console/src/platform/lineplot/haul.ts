// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, lineplot, type panel } from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Access, LinePlot, Mosaic } from "@synnaxlabs/pluto";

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
 * Returns a function that adds a yielding tab-create item to the items of a channel
 * drag. The layout opens the item as a new line plot of the channels where a pane takes
 * a new tab. A drag with no channel a plot can draw, or a user who may not create line
 * plots, gets no item.
 */
export const useAddCreateHaulItem = (): ((items: Haul.Item[]) => Haul.Item[]) => {
  const { filter } = LinePlot.useChannelDrop();
  const canCreate = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  return (items) => {
    const channels = filter(items);
    if (!canCreate || channels.length === 0) return items;
    const key = `${CREATE_KEY_PREFIX}${channels.map(({ key }) => key).join(",")}`;
    return [...items, Mosaic.createTabCreateHaulItem(key, { yielding: true })];
  };
};

/**
 * Returns a function that resolves the key of a dropped tab-create item from
 * {@link useAddCreateHaulItem}. It creates the line plot and resolves to its tab. Any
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
