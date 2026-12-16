// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type group, type Synnax } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { DataType, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findLastButton } from "@/platform/modals/testutil";
import { renderPane, renderRows } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";
import { createTestClientWithGrants, MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

// The pane of a calculated channel colors its expression, which needs Monaco.
const renderCalculatedPane = async (as: Synnax = client): Promise<void> => {
  const ch = await createTestCalculatedChannel(client);
  await renderPane({
    client: as,
    listItem: Channel.SEARCH_LIST_ITEMS.channel,
    item: createResource(channel.resourceID(ch.key), ch.name),
  });
};

/** @returns the code that the pane's preview shows, with Monaco's spaces made plain. */
const previewText = (): string | undefined =>
  document
    .querySelector(".console-code-preview pre")
    ?.textContent.replaceAll("\u00a0", " ");

describe("channel/search pane", { timeout: MONACO_TIMEOUT }, () => {
  it("should show the expression of the calculation", async () => {
    await renderCalculatedPane();
    await waitFor(() => expect(previewText()).toBe("return 1"), {
      timeout: MONACO_TIMEOUT,
    });
  });

  it("should show no expression when the user cannot retrieve the calculation", async () => {
    await renderCalculatedPane(
      await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      }),
    );
    expect(await screen.findByText("Calculated")).toBeTruthy();
    expect(document.querySelector(".console-code-preview")).toBeNull();
  });

  it("should edit the calculation of a calculated channel in place of a rename", async () => {
    await renderCalculatedPane();
    expect(await screen.findByText("Edit calculation")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should not edit the calculation without update access", async () => {
    await renderCalculatedPane(
      await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      }),
    );
    expect(await screen.findByText("Calculated")).toBeTruthy();
    expect(screen.queryByText("Edit calculation")).toBeNull();
  });

  it("should rename in place of an edit when the user cannot retrieve the calculation", async () => {
    await renderCalculatedPane(
      await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        update: [channel.TYPE_RESOURCE_ID],
      }),
    );
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Edit calculation")).toBeNull();
  });
});

describe("channel/search rename", () => {
  it("should ask before a rename edits a program that names the channel", async () => {
    const ch = await client.channels.create({
      name: `ch_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.arcs.create({
      name: `program_${id.create()}`,
      type: "automation",
      source: {
        mode: "text",
        text: { raw: `func a() f64 {\n    return ${ch.name}\n}` },
      },
    });
    await renderPane({
      client,
      listItem: Channel.SEARCH_LIST_ITEMS.channel,
      item: createResource(channel.resourceID(ch.key), ch.name),
    });
    fireEvent.click(await screen.findByText("Rename"));
    const name = `renamed_${id.create()}`;
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: name } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText(`Rename channel ${ch.name} to ${name}`);
    await waitFor(() =>
      expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
    );
    fireEvent.click(findLastButton("Rename"));
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).name).toBe(name),
    );
  });
});

interface Shown {
  item: HTMLElement;
  name: HTMLElement;
  folder: HTMLElement;
}

/** Renders the channel's row in a list of width, once its folder shows. */
const renderRow = async (
  ch: channel.Channel,
  folder: string,
  width: number,
): Promise<Shown> => {
  await renderRows({
    client,
    listItem: Channel.SEARCH_LIST_ITEMS.channel,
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
  it("should emphasize the folder and keep the channel facts muted on hover", async () => {
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client, folder);
    const { item, folder: shown } = await renderRow(ch, folder.name, 600);
    const idle = resolve("var(--pluto-gray-l9)");
    expect(computed(shown, "color")).toBe(idle);
    await userEvent.hover(item);
    expect(computed(shown, "color")).toBe(resolve("var(--pluto-gray-l10)"));
    expect(computed(screen.getByText("Virtual"), "color")).toBe(idle);
    expect(computed(screen.getByText(ch.dataType.toString()), "color")).toBe(idle);
  });

  it("should show the folder right after the name in a wide list", async () => {
    const folder = await createChannelGroup(client);
    const ch = await newVirtualChannel(client, folder);
    const { item, name, folder: shown } = await renderRow(ch, folder.name, 600);
    const gap = shown.getBoundingClientRect().left - name.getBoundingClientRect().right;
    const room =
      item.getBoundingClientRect().right - shown.getBoundingClientRect().right;
    expect(gap).toBeLessThan(room);
  });

  it("should fade the folder before the name in a narrow list", async () => {
    let folder: group.Group | undefined;
    const path: string[] = [];
    for (let i = 0; i < 4; i++) {
      folder = await createChannelGroup(client, folder);
      path.push(folder.name);
    }
    const ch = await newVirtualChannel(client, folder);
    const { item, name, folder: shown } = await renderRow(ch, path.join("."), 340);
    // A name narrower than its text by a fraction of a pixel scrolls, and so fades.
    const text = document.createRange();
    text.selectNodeContents(name);
    expect(name.getBoundingClientRect().width).toBeGreaterThanOrEqual(
      text.getBoundingClientRect().width,
    );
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
    const { item, name } = await renderRow(ch, folder.name, 300);
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(
      item.getBoundingClientRect().right,
    );
  });
});
