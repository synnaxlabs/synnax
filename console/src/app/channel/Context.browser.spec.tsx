// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { createTestClient, newVirtualChannel } from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import { fireEvent, screen, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/app/channel";
import { renderResourceMenu } from "@/platform/tree/testutil";

const client = createTestClient();

const renderSelect = async (
  value: channel.Key,
  query?: PChannel.ListQuery,
): Promise<void> => {
  await renderResourceMenu(
    <Channel.Context>
      <PChannel.SelectSingle value={value} onChange={vi.fn()} query={query} />
    </Channel.Context>,
    { client },
  );
};

const expectChannelMenu = async (): Promise<void> => {
  const menu = await screen.findByRole("menu");
  for (const text of ["Copy", "Delete", "Reload Console"])
    expect(await within(menu).findByText(text)).toBeTruthy();
};

describe("app channel context", () => {
  it("should open the channel menu on an option of a channel select", async () => {
    const ch = await newVirtualChannel(client);
    await renderSelect(0, { where: { key: { in: [ch.key] } } });
    fireEvent.click(screen.getByRole("button", { name: "Channel" }));
    fireEvent.contextMenu(await screen.findByText(ch.name));
    await expectChannelMenu();
  });

  it("should open the channel menu on the chosen channel", async () => {
    const ch = await newVirtualChannel(client);
    await renderSelect(ch.key);
    fireEvent.contextMenu(await screen.findByText(ch.name));
    await expectChannelMenu();
  });

  it("should put the items of the surface first in the channel menu", async () => {
    const ch = await newVirtualChannel(client);
    const Surface = (): ReactElement | null => {
      const renderMenu = PChannel.useMenu();
      if (renderMenu == null) return null;
      return renderMenu({
        keys: [ch.key],
        primaryMenuItems: <Menu.Item itemKey="isolate">Isolate</Menu.Item>,
      });
    };
    await renderResourceMenu(
      <Channel.Context>
        <Surface />
      </Channel.Context>,
      { client },
    );
    await screen.findByText("Copy");
    expect(screen.getAllByRole("menuitem")[0].textContent).toBe("Isolate");
  });
});
