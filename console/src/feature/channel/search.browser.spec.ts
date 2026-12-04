// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type group } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { DataType, id } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderSearchItems } from "@/feature/channel/testutil";
import { createResource } from "@/platform/tree/testutil";

const client = createTestClient();

interface Shown {
  item: HTMLElement;
  name: HTMLElement;
  folder: HTMLElement;
}

/** Renders the channel's search item in a list of width, once its folder shows. */
const renderItem = async (
  ch: channel.Channel,
  folder: string,
  width: number,
): Promise<Shown> => {
  await renderSearchItems({
    client,
    items: [createResource(channel.resourceID(ch.key), ch.name)],
    width,
  });
  const shown = await screen.findByText(folder, { exact: true });
  await document.fonts.ready;
  return {
    item: screen.getByRole("option"),
    name: screen.getByText(ch.name, { exact: true }),
    folder: shown,
  };
};

describe("channel/search layout", () => {
  it("should show the folder right after the name in a wide list", async () => {
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client, folder);
    const { name, folder: shown } = await renderItem(ch, folder.name, 600);
    const gap = shown.getBoundingClientRect().left - name.getBoundingClientRect().right;
    expect(gap).toBeLessThan(16);
  });

  it("should fade the folder before the name in a narrow list", async () => {
    let folder: group.Group | undefined;
    const path: string[] = [];
    for (let i = 0; i < 4; i++) {
      folder = await createChannelGroup(client, folder);
      path.push(folder.name);
    }
    const ch = await newVirtualChannel(client, folder);
    const { item, name, folder: shown } = await renderItem(ch, path.join("."), 240);
    expect(name.scrollWidth).toBeLessThanOrEqual(name.clientWidth);
    expect(shown.scrollWidth).toBeGreaterThan(shown.clientWidth);
    expect(item.scrollWidth).toBeLessThanOrEqual(item.clientWidth);
  });

  it("should fade a name too long for the list inside its item", async () => {
    const folder = await createChannelGroup(client);
    const ch = await client.channels.create({
      name: `pt_ullage_tank_pressure_transducer_main_oxidizer_feed_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
      group: folder.key,
    });
    const { item, name } = await renderItem(ch, folder.name, 300);
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(
      item.getBoundingClientRect().right,
    );
  });
});
