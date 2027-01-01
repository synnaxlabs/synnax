// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  framer,
  type group,
  lineplot,
  log,
  panel,
  project,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createPanelProject,
  createTestClient,
  createTestClientWithPolicy,
  holdRequests,
  newStoredChannel,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { DataType, id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { createProgram } from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findLastButton } from "@/platform/modals/testutil";
import { focusResource } from "@/platform/panel/testutil";
import { renderPane, renderPanes, renderRows } from "@/platform/search/testutil";
import { createResource, renderResourceMenu } from "@/platform/tree/testutil";
import { createTestClientWithGrants, getBySelector, MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

const renderChannelPane = async (ch: channel.Channel, as: Synnax = client) =>
  await renderPane({
    client: as,
    listItem: Channel.SEARCH_LIST_ITEMS.channel,
    item: createResource(channel.resourceID(ch.key), ch.name),
  });

// The pane of a calculated channel colors its expression, which needs Monaco.
const renderCalculatedPane = async (as: Synnax = client) =>
  await renderChannelPane(await createTestCalculatedChannel(client), as);

/** @returns the code that the pane's preview shows. */
const previewText = (): string | undefined =>
  document.querySelector(".console-code-preview pre")?.textContent;

describe("channel/search pane", { timeout: MONACO_TIMEOUT }, () => {
  it("should show the expression of the calculation", async () => {
    await renderCalculatedPane();
    await waitFor(() => expect(previewText()).toBe("return 1"), {
      timeout: MONACO_TIMEOUT,
    });
  });

  it("should show no expression and no edit when the user cannot retrieve the calculation", async () => {
    await renderCalculatedPane(
      await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      }),
    );
    expect(await screen.findByText("Calculated")).toBeTruthy();
    expect(document.querySelector(".console-code-preview")).toBeNull();
    expect(screen.queryByText("Edit calculation")).toBeNull();
  });

  it("should edit the calculation of a calculated channel in place of a rename", async () => {
    await renderCalculatedPane();
    expect(await screen.findByText("Edit calculation")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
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

  it("should offer the page and a new plot for a stored channel", async () => {
    const ch = await newStoredChannel(client);
    await renderChannelPane(ch);
    // The type shows once the channel loads, and the labels depend on the channel.
    expect(await screen.findByText(ch.dataType.toString())).toBeTruthy();
    expect(screen.getByText("Open")).toBeTruthy();
    expect(screen.getByText("Create plot")).toBeTruthy();
  });

  it("should add the channel to the focused line plot", async () => {
    const ch = await newStoredChannel(client);
    const plot = await client.linePlots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const store = await renderChannelPane(ch);
    await act(async () => {
      await focusResource(client, store, lineplot.resourceID(plot.key), plot.project);
    });
    fireEvent.click(await screen.findByText("Add to plot"));
    await waitFor(async () =>
      expect((await client.linePlots.retrieve(plot.key)).channels.y1).toContain(ch.key),
    );
  });

  it("should not offer to add a channel of another project to the focused plot", async () => {
    const usable = await newStoredChannel(client);
    const foreign = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      project: await createPanelProject(client),
    });
    const plot = await client.linePlots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const { store, highlight } = await renderPanes({
      client,
      listItem: Channel.SEARCH_LIST_ITEMS.channel,
      items: [usable, foreign].map((ch) =>
        createResource(channel.resourceID(ch.key), ch.name),
      ),
    });
    await act(async () => {
      await focusResource(client, store, lineplot.resourceID(plot.key), plot.project);
    });
    await screen.findByText("Add to plot");
    highlight(1);
    await screen.findByText("Open");
    expect(screen.queryByText("Add to plot")).toBeNull();
  });

  it("should not offer to add a channel to a focused plot that the user cannot edit", async () => {
    const ch = await newStoredChannel(client);
    const plot = await client.linePlots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [channel, lineplot, panel, project].map((t) => t.TYPE_RESOURCE_ID),
    });
    const store = await renderChannelPane(ch, viewer);
    await act(async () => {
      const id = lineplot.resourceID(plot.key);
      const { panelKey } = await focusResource(client, store, id, plot.project);
      // The pane knows what has the focus once the panel loads.
      await viewer.panels.retrieve(panelKey);
    });
    expect(await screen.findByText("Open")).toBeTruthy();
    expect(screen.queryByText("Add to plot")).toBeNull();
  });

  it("should show the description of the channel", async () => {
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      description: "Pressure at the inlet",
    });
    await renderChannelPane(ch);
    await screen.findByText("Pressure at the inlet");
  });

  it("should add a plottable channel to the focused log", async () => {
    const ch = await newStoredChannel(client);
    const doc = await client.logs.create({
      project: await createPanelProject(client),
      name: uniqueName("log"),
    });
    const store = await renderChannelPane(ch);
    await act(async () => {
      await focusResource(client, store, log.resourceID(doc.key), doc.project);
    });
    fireEvent.click(await screen.findByText("Add to log"));
    await waitFor(async () => {
      const { channels } = await client.logs.retrieve(doc.key);
      expect(channels.map((entry) => entry.channel)).toContain(ch.key);
    });
  });

  it("should not rename a built-in channel", async () => {
    const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
    await renderChannelPane(builtin);
    expect(await screen.findByText(builtin.dataType.toString())).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should not rename a channel without update access", async () => {
    const ch = await newStoredChannel(client);
    const restricted = await createTestClientWithGrants(client, {
      retrieve: [channel.TYPE_RESOURCE_ID],
    });
    await renderChannelPane(ch, restricted);
    expect(await screen.findByText(ch.dataType.toString())).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });
});

describe("channel/search preview", () => {
  const getPreview = (): HTMLElement =>
    getBySelector(document.body, ".console-channel-preview");

  const renderChannelPanes = async (channels: channel.Channel[], as: Synnax = client) =>
    await renderPanes({
      client: as,
      listItem: Channel.SEARCH_LIST_ITEMS.channel,
      items: channels.map((ch) => createResource(channel.resourceID(ch.key), ch.name)),
    });

  it("should show the last 2 min of data of a channel", async () => {
    const ch = await newStoredChannel(client);
    const start = TimeStamp.now().sub(TimeSpan.seconds(3));
    await client.write(start, {
      time: [0, 1, 2].map((s) => start.add(TimeSpan.seconds(s))),
      [ch.key]: [1, 2, 3],
    });
    await renderChannelPanes([ch]);
    await screen.findByText("Live");
    await screen.findByText("2 min ago");
  });

  it("should say so when a channel has no data", async () => {
    await renderChannelPanes([await newStoredChannel(client)]);
    await screen.findByText("No data yet");
  });

  it("should hold its room before it draws, and open no WebGL context", async () => {
    const { highlight } = await renderChannelPanes([
      await newStoredChannel(client),
      await newStoredChannel(client),
    ]);
    await screen.findByText("No data yet");
    expect(getPreview().querySelectorAll("canvas")).toHaveLength(2);
    expect(getPreview().querySelector(".pluto-canvas--gl")).toBeNull();
    const { height } = getPreview().getBoundingClientRect();
    expect(height).toBeGreaterThan(0);
    // Nothing is awaited from here, so no timer can draw the second preview.
    highlight(1);
    expect(getPreview().querySelector("canvas")).toBeNull();
    expect(getPreview().getBoundingClientRect().height).toBe(height);
  });

  it("should draw nothing and read no uses for a channel that the user passes", async () => {
    const channels = await Promise.all(
      Array.from({ length: 5 }, async () => await newStoredChannel(client)),
    );
    const uses = holdRequests(
      client,
      (target, req) =>
        target === "/channel/retrieve" &&
        channel.retrieveRequestZ.parse(req).includeUses === true,
    );
    const { highlight } = await renderChannelPanes(channels);
    await screen.findByText("No data yet");
    await waitFor(() => expect(uses.sent()).toBe(1));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const wait = (ms: number): void =>
      act(() => {
        vi.advanceTimersByTime(ms);
      });
    channels.slice(1).forEach((_, i) => {
      highlight(i + 1);
      wait(149);
      expect(getPreview().querySelector("canvas")).toBeNull();
    });
    expect(uses.sent()).toBe(1);
    wait(1);
    expect(getPreview().querySelectorAll("canvas")).toHaveLength(2);
  });

  it("should show no preview to a user who cannot read the data", async () => {
    const [readable, hidden] = [
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    const limited = await createTestClientWithPolicy(client, {
      name: id.create(),
      objects: [
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
        framer.resourceID(readable.key.toString()),
      ],
      actions: ["retrieve"],
    });
    const { highlight } = await renderChannelPanes([readable, hidden], limited);
    await screen.findByText("No data yet");
    highlight(1);
    await screen.findByText(hidden.dataType.toString());
    expect(document.querySelector(".console-channel-preview")).toBeNull();
  });

  it("should show no preview for a channel that opens in a log", async () => {
    await renderChannelPanes([
      await client.channels.create({
        name: `ch_${id.create()}`,
        dataType: DataType.STRING,
        virtual: true,
      }),
    ]);
    await screen.findByText("Create log");
    expect(document.querySelector(".console-channel-preview")).toBeNull();
  });
});

describe("channel/search facts", () => {
  /** @returns the text of the fact with a label, once it shows. */
  const findFact = async (label: string): Promise<string | null | undefined> =>
    (await screen.findByText(label)).nextElementSibling?.textContent;

  it("should name the folder of the channel", async () => {
    const folder = await createChannelGroup(client);
    await renderChannelPane(await newVirtualChannel(client, folder));
    expect(await findFact("Folder")).toBe(folder.name);
  });

  it("should name what reads the channel", async () => {
    const ch = await newVirtualChannel(client);
    const name = uniqueName("reader");
    await client.calculations.create({ name, expression: `return ${ch.name} * 2` });
    await renderChannelPane(ch);
    expect(await findFact("Read by")).toBe(name);
    const icon = getBySelector(document.body, ".console-used-by__summary svg");
    expect(icon.classList).toContain("lyra-icon--calculation");
    expect(screen.queryByText("Written by")).toBeNull();
  });

  it(
    "should not name the calculation that the pane shows as code",
    async () => {
      const source = await newVirtualChannel(client);
      const name = uniqueName("calc");
      await client.calculations.create({ name, expression: `return ${source.name}` });
      const calculated = await client.channels.retrieve(name);
      await client.calculations.create({
        name: uniqueName("reader"),
        expression: `return ${name}`,
      });
      await renderChannelPane(calculated);
      await screen.findByText("Read by");
      expect(screen.queryByText("Written by")).toBeNull();
    },
    MONACO_TIMEOUT,
  );
});

describe("channel/search menu", () => {
  const renderMenu = async (ch: channel.Channel): Promise<void> => {
    const Item = Channel.SEARCH_LIST_ITEMS.channel;
    assertDefined(Item);
    const item = createResource(channel.resourceID(ch.key), ch.name);
    await renderResourceMenu(createElement(Item.ContextMenu, { item }), { client });
    await screen.findByText("Move to folder");
    await screen.findByText(/^(Create log|Edit calculation)$/);
  };

  it("should offer the rename of the palette once", async () => {
    await renderMenu(await newVirtualChannel(client));
    expect(screen.getAllByText("Rename")).toHaveLength(1);
  });

  it("should offer Rename beside the edit of a calculation", async () => {
    await renderMenu(await createTestCalculatedChannel(client));
    expect(screen.getAllByText("Edit calculation")).toHaveLength(1);
    expect(screen.getAllByText("Rename")).toHaveLength(1);
  });
});

describe("channel/search rename", () => {
  it("should show a taken name in the rename dialog, with no change dialog", async () => {
    const [ch, taken] = [
      await newVirtualChannel(client),
      await newVirtualChannel(client),
    ];
    await renderChannelPane(ch);
    fireEvent.click(await screen.findByText("Rename"));
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: taken.name } });
    fireEvent.click(findLastButton("Save"));
    await screen.findByText(`A channel named ${taken.name} already exists`);
    expect(screen.queryByText(`Rename channel ${ch.name} to ${taken.name}`)).toBeNull();
    expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
  });

  it("should ask before a rename edits a program that names the channel", async () => {
    const ch = await newVirtualChannel(client);
    await createProgram(client, ch.name);
    await renderChannelPane(ch);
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
