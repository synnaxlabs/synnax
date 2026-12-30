// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DisconnectedError,
  lineplot,
  type panel,
  query,
  type Synnax as Client,
  ValidationError,
} from "@synnaxlabs/client";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Access, Mosaic, Synnax } from "@synnaxlabs/pluto";

import { ChannelView } from "@/platform/channel-view";
import { plan } from "@/platform/lineplot/plan";
import { useCreateTab } from "@/platform/lineplot/useCreate";
import { Panel } from "@/platform/panel";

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
 * new tab. With no channel that opens in a plot by default, or no grant to create line
 * plots, returns no item. A channel that the cache does not hold counts as one that
 * opens in a plot.
 */
export const createHaulItems = (
  channels: channel.Key[],
  client: Client,
): Haul.Item[] => {
  const plottable = channels.some((key) => {
    const ch = client.channels.watch(key).getCached();
    return !query.isLive(ch) || ChannelView.of(ch) === "plot";
  });
  if (!plottable || !Access.createGranted({ client, id: lineplot.TYPE_RESOURCE_ID }))
    return [];
  const key = `${CREATE_KEY_PREFIX}${channels.join(",")}`;
  return [Mosaic.createTabCreateHaulItem(key, { yielding: true })];
};

/**
 * Returns a function that resolves the key of a dropped tab-create item from
 * {@link createHaulItems}. It creates the line plot and resolves to its tab. It rejects
 * when {@link plan} refuses the channels, or when they belong to another project than
 * the layout. Any other key resolves to undefined.
 */
export const useResolveCreateHaulKey = (): ((
  key: string,
) => Promise<panel.NewTab | undefined> | undefined) => {
  const client = Synnax.use();
  const createTab = useCreateTab();
  const inOpenProject = Panel.useGetInOpenProject();
  const create = async (keys: channel.Key[]): Promise<panel.NewTab | undefined> => {
    if (client == null) throw new DisconnectedError();
    const found = new Map(
      (await client.channels.retrieve(keys)).map(({ key, payload }) => [key, payload]),
    );
    const { plotted, project, refusal } = plan(
      keys.flatMap((key) => found.get(key) ?? []),
    );
    if (refusal != null) throw new ValidationError(refusal);
    if (plotted.length === 0)
      throw new ValidationError("A line plot cannot show these channels");
    if (!inOpenProject(project)) throw new ValidationError(Panel.OTHER_PROJECT);
    return await createTab({ channels: { y1: plotted } });
  };
  return (key) => {
    const channels = parseCreateKey(key);
    return channels == null ? undefined : create(channels);
  };
};
