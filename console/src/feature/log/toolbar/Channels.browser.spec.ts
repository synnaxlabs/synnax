// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, log, type Synnax } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { Channel } from "@synnaxlabs/pluto";
import { color, id } from "@synnaxlabs/x";
import { assertDefined, expectAlways } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type DragEvent, type ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Toolbar } from "@/feature/log/toolbar";
import { client, renderLog } from "@/feature/log/toolbar/testutil";
import { pickOption } from "@/testutil";

const createChannel = async (
  dataType: DataType = DataType.FLOAT32,
  name: string = id.create(),
): Promise<channel.Key> => {
  const ch = await client.channels.create({
    name,
    dataType,
    virtual: true,
  });
  return ch.key;
};

const entry = (
  channelKey: channel.Key,
  overrides: Partial<log.ChannelEntry> = {},
): log.ChannelEntry => log.channelEntryZ.parse({ channel: channelKey, ...overrides });

const roles = new RoleClients(client);

const renderChannels = (channels: log.ChannelEntry[] = [], as?: Synnax) =>
  renderLog(Toolbar, { log: { channels }, as });

// The channel rows, not counting the add-channel row.
const channelRows = (): HTMLElement[] =>
  within(screen.getByRole("list", { name: "Log channels" })).queryAllByRole("listitem");

describe("Log toolbar channels tab", () => {
  it("renders no channel rows when there are no channels", async () => {
    await renderChannels();
    expect(await screen.findByText("Add channel")).toBeDefined();
    await waitFor(() => expect(channelRows()).toHaveLength(0));
  });

  it("renders a row for each channel", async () => {
    await renderChannels([entry(await createChannel()), entry(await createChannel())]);
    await waitFor(() => expect(channelRows()).toHaveLength(2));
  });

  it("renders the configured channel alias", async () => {
    await renderChannels([entry(await createChannel(), { alias: "pressure" })]);
    expect(await screen.findByDisplayValue("pressure")).toBeDefined();
  });

  it("limits an alias to 64 characters, counting an emoji as one", async () => {
    const key = await createChannel();
    const { key: logKey } = await renderChannels([entry(key)]);
    const { name } = await client.channels.retrieve(key);
    fireEvent.change(await screen.findByPlaceholderText(name), {
      target: { value: "😀".repeat(65) },
    });
    await waitFor(async () =>
      expect((await client.logs.retrieve(logKey)).channels[0].alias).toBe(
        "😀".repeat(64),
      ),
    );
  });

  it("renders an absent precision as an empty field with an auto chip", async () => {
    await renderChannels([entry(await createChannel())]);
    const [row] = await waitFor(() => {
      const rows = channelRows();
      expect(rows).toHaveLength(1);
      return rows;
    });
    expect(within(row).getByText("Auto")).toBeDefined();
    expect(within(row).queryByLabelText("Auto")).toBeNull();
  });

  it("clears the precision with the Auto button", async () => {
    const ch = await createChannel();
    const { key } = await renderChannels([entry(ch, { precision: 3 })]);
    expect(await screen.findByDisplayValue("3")).toBeDefined();
    fireEvent.click(await screen.findByLabelText("Auto"));
    await waitFor(async () =>
      expect(
        (await client.logs.retrieve({ key })).channels[0].precision,
      ).toBeUndefined(),
    );
  });

  it("rounds a typed fractional precision to a whole number", async () => {
    const ch = await createChannel();
    const { key } = await renderChannels([entry(ch, { precision: 3 })]);
    const input = await screen.findByDisplayValue("3");
    fireEvent.change(input, { target: { value: "4.6" } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect((await client.logs.retrieve({ key })).channels[0].precision).toBe(5),
    );
  });

  it("clamps a typed precision to 17", async () => {
    const ch = await createChannel();
    const { key } = await renderChannels([entry(ch, { precision: 3 })]);
    const input = await screen.findByDisplayValue("3");
    fireEvent.change(input, { target: { value: "40" } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect((await client.logs.retrieve({ key })).channels[0].precision).toBe(17),
    );
  });

  it("clears the precision when its field is emptied", async () => {
    const ch = await createChannel();
    const { key } = await renderChannels([entry(ch, { precision: 3 })]);
    const input = await screen.findByDisplayValue("3");
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect(
        (await client.logs.retrieve({ key })).channels[0].precision,
      ).toBeUndefined(),
    );
  });

  it("removes a channel row with the clear button on its channel icon", async () => {
    const removed = await createChannel();
    const kept = await createChannel();
    await renderChannels([entry(removed), entry(kept)]);
    const { name } = await client.channels.retrieve(removed);
    fireEvent.click(await screen.findByLabelText(`Clear ${name}`));
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    expect(screen.queryByLabelText(`Clear ${name}`)).toBeNull();
  });

  it("swaps a row's channel for the one picked in its select", async () => {
    const from = await createChannel();
    const to = await createChannel();
    await renderChannels([entry(from)]);
    const [fromCh, toCh] = await client.channels.retrieve([from, to]);
    await screen.findByLabelText(`Clear ${fromCh.name}`);
    fireEvent.click(screen.getAllByText(fromCh.name)[0]);
    await pickOption(toCh.name, "Search channels...");
    expect(await screen.findByLabelText(`Clear ${toCh.name}`)).toBeDefined();
    expect(screen.queryByLabelText(`Clear ${fromCh.name}`)).toBeNull();
    expect(channelRows()).toHaveLength(1);
  });

  it("omits a channel already in the log from a row's select", async () => {
    const prefix = id.create();
    const row = await createChannel(DataType.FLOAT32, `${prefix}_row`);
    const other = await createChannel(DataType.FLOAT32, `${prefix}_other`);
    await createChannel(DataType.FLOAT32, `${prefix}_free`);
    await renderChannels([entry(row), entry(other)]);
    await screen.findByLabelText(`Clear ${prefix}_row`);
    fireEvent.click(screen.getAllByText(`${prefix}_row`)[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(`${prefix}_free`) });
    expect(
      screen.queryByRole("option", { name: new RegExp(`${prefix}_other`) }),
    ).toBeNull();
  });

  it("omits a channel already in the log from the add row's select", async () => {
    const prefix = id.create();
    const row = await createChannel(DataType.FLOAT32, `${prefix}_row`);
    await createChannel(DataType.FLOAT32, `${prefix}_free`);
    await renderChannels([entry(row)]);
    await screen.findByLabelText(`Clear ${prefix}_row`);
    fireEvent.click(screen.getByText("Add channel"));
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(`${prefix}_free`) });
    expect(
      screen.queryByRole("option", { name: new RegExp(`${prefix}_row`) }),
    ).toBeNull();
  });

  it("offers no video channel", async () => {
    const prefix = id.create();
    await createChannel(DataType.FLOAT32, `${prefix}_number`);
    await createChannel(DataType.VIDEO, `${prefix}_video`);
    await renderChannels();
    fireEvent.click(await screen.findByText("Add channel"));
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(`${prefix}_number`) });
    expect(
      screen.queryByRole("option", { name: new RegExp(`${prefix}_video`) }),
    ).toBeNull();
  });

  describe("drop on a row's select", () => {
    const DRAG = { dataTransfer: new DataTransfer() };

    const renderWithSource = async (held: channel.Key[], dragged: channel.Key) => {
      const Source = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source" });
        return createElement("button", {
          "aria-label": "Drag channel",
          onDragStart: (event: DragEvent) =>
            startDrag({
              event,
              items: [Channel.createHaulItem(dragged)],
              preview: null,
            }),
        });
      };
      const WithSource = (): ReactElement =>
        createElement(
          Haul.Provider,
          null,
          createElement(Source),
          createElement(Toolbar),
        );
      return await renderLog(WithSource, {
        log: { channels: held.map((k) => entry(k)) },
      });
    };

    const selectOf = async (name: string): Promise<HTMLElement> => {
      await screen.findByLabelText(`Clear ${name}`);
      const trigger = screen.getAllByText(name)[0].closest("button");
      assertDefined(trigger);
      return trigger;
    };

    it("should highlight another row's select for a channel not in the log", async () => {
      const [a, b, free] = await Promise.all([
        createChannel(),
        createChannel(),
        createChannel(),
      ]);
      await renderWithSource([a, b], free);
      const [bCh] = await client.channels.retrieve([b]);
      const target = await selectOf(bCh.name);
      fireEvent.dragStart(screen.getByRole("button", { name: "Drag channel" }), DRAG);
      expect(dropHighlight(target)).toBe("light");
      fireEvent.dragEnter(target, DRAG);
      expect(dropHighlight(target)).toBe("strong");
    });

    const channelsOf = async (key: log.Key): Promise<channel.Key[]> =>
      (await client.logs.retrieve(key)).channels.map((e) => e.channel);

    const addRowSelect = (): HTMLElement => {
      const trigger = screen.getByText("Add channel").closest("button");
      assertDefined(trigger);
      return trigger;
    };

    const dropOn = (target: HTMLElement): void => {
      fireEvent.dragStart(screen.getByRole("button", { name: "Drag channel" }), DRAG);
      fireEvent.drop(target, DRAG);
    };

    it("should swap a row's channel for a free channel dropped on its select", async () => {
      const [a, b, free] = await Promise.all([
        createChannel(),
        createChannel(),
        createChannel(),
      ]);
      const { key } = await renderWithSource([a, b], free);
      const [bCh] = await client.channels.retrieve([b]);
      dropOn(await selectOf(bCh.name));
      await waitFor(async () => expect(await channelsOf(key)).toEqual([a, free]));
    });

    it("should add a free channel dropped on the add row", async () => {
      const [a, free] = await Promise.all([createChannel(), createChannel()]);
      const { key } = await renderWithSource([a], free);
      const [aCh] = await client.channels.retrieve([a]);
      await selectOf(aCh.name);
      dropOn(addRowSelect());
      await waitFor(async () => expect(await channelsOf(key)).toEqual([a, free]));
    });

    it("should not add a channel in the log dropped on the add row", async () => {
      const a = await createChannel();
      const { key } = await renderWithSource([a], a);
      const [aCh] = await client.channels.retrieve([a]);
      await selectOf(aCh.name);
      fireEvent.dragStart(screen.getByRole("button", { name: "Drag channel" }), DRAG);
      expect(dropHighlight(addRowSelect())).toBe("none");
      fireEvent.drop(addRowSelect(), DRAG);
      await expectAlways(async () => expect(await channelsOf(key)).toEqual([a]));
    });

    it("should not add a video channel dropped on the add row", async () => {
      const a = await createChannel();
      const { key } = await renderWithSource([a], await createChannel(DataType.VIDEO));
      const [aCh] = await client.channels.retrieve([a]);
      await selectOf(aCh.name);
      fireEvent.dragStart(screen.getByRole("button", { name: "Drag channel" }), DRAG);
      expect(dropHighlight(addRowSelect())).toBe("none");
      fireEvent.drop(addRowSelect(), DRAG);
      await expectAlways(async () => expect(await channelsOf(key)).toEqual([a]));
    });

    it("should not take a channel in the log on another row's select", async () => {
      const [a, b] = await Promise.all([createChannel(), createChannel()]);
      const { key } = await renderWithSource([a, b], a);
      const [bCh] = await client.channels.retrieve([b]);
      const target = await selectOf(bCh.name);
      fireEvent.dragStart(screen.getByRole("button", { name: "Drag channel" }), DRAG);
      fireEvent.dragEnter(target, DRAG);
      expect(dropHighlight(target)).toBe("none");
      fireEvent.drop(target, DRAG);
      await expectAlways(async () => {
        const { channels } = await client.logs.retrieve(key);
        expect(channels.map((e) => e.channel)).toEqual([a, b]);
      });
    });
  });

  it("offers a free channel past a page of channels in the log", async () => {
    const prefix = id.create();
    const used = await Promise.all(
      Array.from({ length: 11 }, (_, i) =>
        createChannel(DataType.FLOAT32, `${prefix}_${i}`),
      ),
    );
    // Search ranks a longer name lower, so this one misses the first page.
    const free = `${prefix}_free_channel_with_a_much_longer_name`;
    await createChannel(DataType.FLOAT32, free);
    await renderChannels(used.map((key) => entry(key)));
    await screen.findByLabelText(`Clear ${prefix}_0`);
    fireEvent.click(screen.getAllByText(`${prefix}_0`)[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(free) });
  });

  it("offers a channel again once its row is removed", async () => {
    const prefix = id.create();
    const row = await createChannel(DataType.FLOAT32, `${prefix}_row`);
    const removed = await createChannel(DataType.FLOAT32, `${prefix}_removed`);
    await renderChannels([entry(row), entry(removed)]);
    fireEvent.click(await screen.findByLabelText(`Clear ${prefix}_removed`));
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    fireEvent.click(screen.getAllByText(`${prefix}_row`)[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(`${prefix}_removed`) });
  });

  it("keeps a row's open select and search when the log's channels change", async () => {
    const prefix = id.create();
    const row = await createChannel(DataType.FLOAT32, `${prefix}_row`);
    const other = await createChannel(DataType.FLOAT32, `${prefix}_other`);
    const { key } = await renderChannels([entry(row), entry(other)]);
    await screen.findByLabelText(`Clear ${prefix}_row`);
    fireEvent.click(screen.getAllByText(`${prefix}_row`)[0]);
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByRole("option", { name: new RegExp(`${prefix}_row`) });
    const otherOption = { name: new RegExp(`${prefix}_other`) };
    expect(screen.queryByRole("option", otherOption)).toBeNull();

    await client.logs.dispatch(key, [log.removeChannel({ channel: other })]);

    await screen.findByRole("option", otherOption);
    expect(screen.getByPlaceholderText("Search channels...")).toBe(search);
    expect(search).toHaveProperty("value", prefix);
  });

  describe("color", () => {
    const swatchColor = async (): Promise<string> => {
      const [row] = await waitFor(() => {
        const rows = channelRows();
        expect(rows).toHaveLength(1);
        return rows;
      });
      const swatch = row.querySelector<HTMLElement>(".lyra-color-swatch");
      return swatch?.style.getPropertyValue("--pluto-swatch-color") ?? "";
    };

    it("shows the text color of the log when a channel has no color", async () => {
      await renderChannels([entry(await createChannel())]);
      const auto = await swatchColor();
      expect(auto).not.toBe("");
      expect(auto).not.toBe("#00000000");
    });

    it("links the channel to a named color picked from a palette", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: id.create(),
      });
      const named = await client.colors.create({
        name: id.create(),
        light: "#00ff00",
        group: palette.key,
      });
      const { key } = await renderChannels([entry(await createChannel())]);
      const [row] = await waitFor(() => {
        const rows = channelRows();
        expect(rows).toHaveLength(1);
        return rows;
      });
      const swatch = row.querySelector<HTMLElement>(".lyra-color-swatch");
      if (swatch == null) throw new Error("no swatch in the channel row");
      // The row stays disabled until the write permission loads.
      await waitFor(() =>
        expect(swatch.getAttribute("aria-disabled")).not.toBe("true"),
      );
      fireEvent.click(swatch);
      fireEvent.click(await screen.findByRole("button", { name: named.name }));
      await waitFor(async () =>
        expect((await client.logs.retrieve({ key })).channels[0].color).toEqual({
          type: "named",
          key: named.key,
        }),
      );
    });

    it("lists no color of another project", async () => {
      const other = await client.projects.create({ name: id.create() });
      const shared = await client.colors.create({
        name: id.create(),
        light: "#00ff00",
      });
      const foreign = await client.colors.create({
        name: id.create(),
        light: "#0000ff",
        project: other.key,
      });
      await renderChannels([entry(await createChannel())]);
      const swatch = await waitFor(() => {
        const found = channelRows()[0]?.querySelector(".lyra-color-swatch");
        if (found == null || found.getAttribute("aria-disabled") === "true")
          throw new Error("no enabled swatch in the channel row");
        return found;
      });
      fireEvent.click(swatch);
      expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
      expect(screen.queryByRole("button", { name: foreign.name })).toBeNull();
    });

    it("shows a zero color as transparent black", async () => {
      await renderChannels([
        entry(await createChannel(), {
          color: { type: "fixed", value: color.construct("#00000000") },
        }),
      ]);
      expect(await swatchColor()).toBe("#00000000");
    });
  });

  describe("columns", () => {
    const left = (element: Element | null | undefined): number => {
      if (element == null) throw new Error("no element to measure");
      return element.getBoundingClientRect().left;
    };

    const button = (row: HTMLElement, text: string): Element | null =>
      within(row).getByText(text).closest("button");

    const swatch = (row: HTMLElement): Element | null =>
      row.querySelector(".lyra-color-swatch");

    it("lines up the controls after the alias in every row", async () => {
      await renderChannels([
        entry(await createChannel(), { precision: 1 }),
        entry(await createChannel()),
        entry(await createChannel(DataType.TIMESTAMP)),
        entry(await createChannel(DataType.STRING)),
      ]);
      const [set, auto, timestamp, text] = await waitFor(() => {
        const rows = channelRows();
        expect(rows).toHaveLength(4);
        expect(within(rows[0]).getByText("Standard")).toBeDefined();
        expect(within(rows[1]).getByText("Standard")).toBeDefined();
        expect(within(rows[2]).getByText("Local")).toBeDefined();
        return rows;
      });
      const precision = (row: HTMLElement): Element | null =>
        row.querySelector(".console-log__channel-precision");
      expect(left(button(auto, "Standard"))).toBe(left(button(set, "Standard")));
      expect(left(button(timestamp, "Precise date"))).toBe(
        left(button(set, "Standard")),
      );
      expect(left(precision(auto))).toBe(left(precision(set)));
      expect(left(button(timestamp, "UTC"))).toBe(left(precision(set)));
      expect(left(swatch(auto))).toBe(left(swatch(set)));
      expect(left(swatch(timestamp))).toBe(left(swatch(set)));
      expect(left(swatch(text))).toBe(left(swatch(set)));
    });
  });

  it("keeps the row of a deleted channel and says that it is deleted", async () => {
    const deleted = await createChannel();
    const { key } = await renderChannels([entry(deleted, { alias: "pressure" })]);
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    await client.channels.delete(deleted);
    expect(await screen.findByText("Deleted channel")).toBeDefined();
    expect(await screen.findByDisplayValue("pressure")).toBeDefined();
    expect((await client.logs.retrieve({ key })).channels).toHaveLength(1);
  });

  it("names the channel again once one is made at its path", async () => {
    const name = id.create();
    const deleted = await createChannel(DataType.FLOAT32, name);
    const { key } = await renderChannels([entry(deleted, { alias: "pressure" })]);
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    await client.channels.delete(deleted);
    await screen.findByText("Deleted channel");
    const made = await createChannel(DataType.FLOAT32, name);
    expect(await screen.findByText(name)).toBeDefined();
    const { channels } = await client.logs.retrieve({ key });
    expect(channels).toHaveLength(1);
    expect(channels[0]).toMatchObject({ channel: made, alias: "pressure" });
  });
});

describe("Log toolbar channels tab permissions", () => {
  const isAddRowFrozen = (result: { container: HTMLElement }) =>
    result.container.querySelector(".console-log__channel-select .lyra--disabled") !=
    null;

  it("should leave the add row live for a subject who may write the log", async () => {
    const ch = await createChannel();
    const { result } = await renderChannels([entry(ch)]);
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    await waitFor(() => expect(isAddRowFrozen(result)).toBe(false));
  });

  const isFrozen = (element: Element | null | undefined): boolean =>
    element?.getAttribute("aria-disabled") === "true";

  const swatch = (result: { container: HTMLElement }): Element | null =>
    result.container.querySelector(".lyra-color-swatch");

  it("should leave a row's controls live for a subject who may write", async () => {
    const { result } = await renderChannels([entry(await createChannel())]);
    const standard = await screen.findByText("Standard");
    await waitFor(() => expect(isAddRowFrozen(result)).toBe(false));
    expect(isFrozen(standard.closest("button"))).toBe(false);
    expect(isFrozen(swatch(result))).toBe(false);
  });

  it("should freeze the number controls of a row for a viewer", async () => {
    const ch = await createChannel();
    const { result } = await renderChannels([entry(ch)], await roles.get("Viewer"));
    const standard = await screen.findByText("Standard");
    await waitFor(() => expect(isFrozen(standard.closest("button"))).toBe(true));
    expect(isFrozen(swatch(result))).toBe(true);
  });

  it("should freeze the timestamp controls of a row for a viewer", async () => {
    const ch = await createChannel(DataType.TIMESTAMP);
    await renderChannels([entry(ch)], await roles.get("Viewer"));
    const local = await screen.findByText("Local");
    await waitFor(() => expect(isFrozen(local.closest("button"))).toBe(true));
    expect(isFrozen(screen.getByText("Precise date").closest("button"))).toBe(true);
  });

  it("should freeze the add row for a viewer", async () => {
    const ch = await createChannel();
    const { result } = await renderChannels([entry(ch)], await roles.get("Viewer"));
    await waitFor(() => expect(channelRows()).toHaveLength(1));
    await waitFor(() => expect(isAddRowFrozen(result)).toBe(true));
  });
});
