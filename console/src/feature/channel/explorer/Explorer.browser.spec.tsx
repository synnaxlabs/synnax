// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, group, panel, type Synnax, view } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  failRequests,
  holdRequests,
  holdResponses,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Channel } from "@/feature/channel";
import { createVirtualChannel } from "@/feature/channel/testutil";
import { Group } from "@/feature/group";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { Modals } from "@/platform/modals";
import { findLastButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import { createTabWrapper } from "@/platform/view/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  createTestClientWithGrants,
  renderLazy,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

const { Content: Explorer } = Channel.Explorer.TAB;

// The items of the tree that the Console mounts above every tab.
const ITEMS: Tree.Items = {
  ...Channel.TREE_ITEMS,
  ...Group.createTreeItems([Channel.GROUP_MEMBER]),
};

interface RenderOptions {
  /** The width of the pane. */
  width?: number;
  /** The client the Console reads through. */
  viewer?: Synnax;
}

/**
 * Renders the explorer in a tab that shows the saved view, or all channels, in a pane
 * of the given width.
 */
const renderExplorer = async (
  shown?: view.View,
  { width, viewer = client }: RenderOptions = {},
): Promise<void> => {
  const { wrapper } = await createTabWrapper({
    client,
    as: viewer,
    tab:
      shown == null
        ? { variant: "view", type: Channel.Explorer.TAB_TYPE }
        : { variant: "resource", resource: view.resourceID(shown.key) },
  });
  await renderLazy(
    <Tree.Provider items={ITEMS}>
      <div style={{ width, height: 600 }}>
        <Explorer />
      </div>
      <Modals.Stack />
    </Tree.Provider>,
    { wrapper },
  );
  await screen.findByPlaceholderText("Search channels...");
};

interface Grouped {
  outer: group.Group;
  inner: group.Group;
  /** Made first, so a list in the order of creation puts it first. */
  zulu: channel.Channel;
  alpha: channel.Channel;
}

/** Creates two channels in a group inside another group. */
const createGrouped = async (): Promise<Grouped> => {
  const tok = uniqueToken();
  const outer = await createChannelGroup(client);
  const inner = await createChannelGroup(client, outer);
  const zulu = await client.channels.create({
    name: `zulu_${tok}`,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: inner.key,
  });
  const alpha = await client.channels.create({
    name: `alpha_${tok}`,
    dataType: DataType.UINT8,
    virtual: true,
    group: inner.key,
  });
  return { outer, inner, zulu, alpha };
};

const createView = async (
  layout: view.ChannelLayout,
  where?: channel.Where,
): Promise<view.View> => {
  const created = await client.views.create({
    name: uniqueName("view"),
    type: "channel",
    where,
    layout,
  });
  onTestFinished(async () => await client.views.delete(created.key));
  return created;
};

/**
 * Creates a calculation whose input is deleted, and waits for the error status that
 * the Core then writes to it.
 * @returns the output channel of the calculation and the description of its status.
 */
const createFailedCalculation = async (): Promise<{
  output: channel.Channel;
  description: string;
}> => {
  const source = await createVirtualChannel(client);
  const calc = await client.calculations.create({
    name: uniqueName("calc"),
    expression: `return ${source.name} * 2`,
  });
  await client.channels.delete(source.key);
  const description = await waitFor(async () => {
    const { status } = await client.calculations.retrieve({
      key: calc.key,
      includeStatus: true,
    });
    expect(status?.variant).toEqual("error");
    expect(status?.description).toBeTruthy();
    return status?.description ?? "";
  });
  return { output: await client.channels.retrieve(calc.output), description };
};

/** Searches the explorer for the channel, and returns its line. */
const findLine = async (ch: channel.Channel): Promise<HTMLElement> => {
  fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
    target: { value: ch.name },
  });
  return await screen.findByRole("listitem", { name: ch.name });
};

/** @returns whether the element a comes before the element b in the document. */
const isBefore = (a: Element, b: Element): boolean =>
  (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;

describe("channel explorer", () => {
  describe("tree", () => {
    it("should show the channels of a filter under their groups, each level by name", async () => {
      const tok = uniqueToken();
      const outer = await createChannelGroup(client);
      const parent = group.resourceID(outer.key);
      const second = await client.groups.create({ name: `b_${tok}`, parent });
      const first = await client.groups.create({ name: `a_${tok}`, parent });
      // The first channel by name sits in the second group by name.
      const early = await client.channels.create({
        name: `alpha_${tok}`,
        dataType: DataType.UINT8,
        virtual: true,
        group: second.key,
      });
      const late = await client.channels.create({
        name: `zulu_${tok}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        group: first.key,
      });
      await renderExplorer(
        await createView("tree", { within: [first.key, second.key] }),
      );
      const earlyItem = await screen.findByRole("treeitem", {
        name: new RegExp(early.name),
      });
      const lateItem = screen.getByRole("treeitem", { name: new RegExp(late.name) });
      const order = [
        screen.getByRole("treeitem", { name: outer.name }),
        screen.getByRole("treeitem", { name: first.name }),
        lateItem,
        screen.getByRole("treeitem", { name: second.name }),
        earlyItem,
      ];
      order.slice(1).forEach((item, i) => expect(isBefore(order[i], item)).toBe(true));
      expect(within(earlyItem).getByText("uint8")).toBeVisible();
      expect(within(lateItem).getByText("float32")).toBeVisible();
    });

    it("should show the channels of a filter in the name order of the tree", async () => {
      const holder = await createChannelGroup(client);
      const tok = uniqueToken();
      // The Core orders a digit before an underscore, and the locale orders the
      // underscore first.
      const [digit, underscore] = await client.channels.create(
        ["x1", "x_"].map((prefix) => ({
          name: `${prefix}_${tok}`,
          dataType: DataType.FLOAT32,
          virtual: true,
          group: holder.key,
        })),
      );
      await renderExplorer(await createView("tree", { within: [holder.key] }));
      const digitItem = await screen.findByRole("treeitem", {
        name: new RegExp(digit.name),
      });
      const underscoreItem = screen.getByRole("treeitem", {
        name: new RegExp(underscore.name),
      });
      expect(isBefore(digitItem, underscoreItem)).toBe(true);
    });

    it("should show a spinner in the search field while a search reads slowly", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("tree", { within: [inner.key] }));
      await screen.findByRole("treeitem", { name: new RegExp(alpha.name) });
      // A read that the new channels started may still run.
      await waitFor(() => expect(screen.queryByLabelText("Loading")).toBeNull());
      const { release } = holdResponses(client, "/channel/retrieve");
      fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
        target: { value: zulu.name },
      });
      await screen.findByLabelText("Loading");
      release();
      await waitFor(() => expect(screen.queryByLabelText("Loading")).toBeNull());
      expect(
        screen.queryByRole("treeitem", { name: new RegExp(alpha.name) }),
      ).toBeNull();
    });

    it("should show the first 100 channels of a filter and say how to see them all", async () => {
      const holder = await createChannelGroup(client);
      const tok = uniqueToken();
      const created = await client.channels.create(
        Array.from({ length: 101 }, (_, i) => ({
          name: `${tok}_${String(i).padStart(3, "0")}`,
          dataType: DataType.FLOAT32,
          virtual: true,
          group: holder.key,
        })),
      );
      onTestFinished(
        async () => await client.channels.delete(created.map(({ key }) => key)),
      );
      await renderExplorer(await createView("tree", { within: [holder.key] }));
      await screen.findByText(
        "Showing the first 100 matches. Search or add a filter to narrow them, or use " +
          "the list to see them all.",
      );
    });

    it("should not say that the groups of a filter are deleted while it reads them", async () => {
      const { inner } = await createGrouped();
      const shown = await createView("list", { within: [inner.key] });
      // A new client has no groups cached, so the chip reads them from the Core.
      const viewer = createTestClient();
      await viewer.connect();
      const { release, sent } = holdRequests(viewer, "/group/retrieve");
      await renderExplorer(shown, { viewer });
      await waitFor(() => expect(sent()).toBeGreaterThan(0));
      expect(screen.queryByText("Deleted group")).toBeNull();
      release();
      expect(await screen.findByText(inner.name)).toBeTruthy();
    });

    it("should say that the groups of a filter are unavailable when it cannot read them", async () => {
      const { inner } = await createGrouped();
      const shown = await createView("list", { within: [inner.key] });
      const viewer = createTestClient();
      await viewer.connect();
      // A late frame of a write to a group makes the viewer read it again in the
      // background, and the viewer drops a read that fails because the Core is
      // unreachable.
      failRequests(viewer, "/group/retrieve", new Unreachable());
      await renderExplorer(shown, { viewer });
      expect(await screen.findByText("Unavailable group")).toBeTruthy();
      expect(screen.queryByText("Deleted group")).toBeNull();
    });

    it.each(view.CHANNEL_LAYOUTS)(
      "should say in the %s layout that no channels match a filter of a deleted group, and clear it",
      async (layout) => {
        await createGrouped();
        const gone = await createChannelGroup(client);
        const shown = await createView(layout, { within: [gone.key] });
        await client.groups.delete(gone.key);
        await renderExplorer(shown);
        expect(await screen.findByText("Deleted group")).toBeTruthy();
        await screen.findByText("No channels match the filter");
        fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
        await waitFor(() => expect(screen.queryByText("Deleted group")).toBeNull());
        await waitFor(() => expect(screen.queryByText(/^No channels/)).toBeNull());
        await waitFor(async () => {
          const stored = await createTestClient().views.retrieve(shown.key);
          expect(stored.where).toBeUndefined();
        });
      },
    );
  });

  describe("list", () => {
    it("should list the channels of a filter by name, each with its group path", async () => {
      const { outer, inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      const first = await screen.findByRole("listitem", { name: alpha.name });
      const second = screen.getByRole("listitem", { name: zulu.name });
      expect(isBefore(first, second)).toBe(true);
      const path = `${outer.name} / ${inner.name}`;
      expect(await within(first).findByText(path)).toBeTruthy();
      expect(within(first).getByText("uint8")).toBeVisible();
      expect(within(second).getByText("float32")).toBeVisible();
    });

    it("should rename a channel from the context menu of its line", async () => {
      const { inner, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      fireEvent.contextMenu(await screen.findByRole("listitem", { name: alpha.name }));
      fireEvent.click(await screen.findByText("Rename"));
      const name = uniqueName("renamed");
      commitTextEdit(await awaitTextEditingElement(), name);
      await expect
        .poll(async () => (await client.channels.retrieve(alpha.key)).name)
        .toBe(name);
    });

    it("should ask before a rename edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const raw = (name: string) => `func a() f64 {\n    return ${name}\n}`;
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: { mode: "text", text: { raw: raw(ch.name) } },
      });
      await renderExplorer(await createView("list", { key: { in: [ch.key] } }));
      fireEvent.contextMenu(await screen.findByRole("listitem", { name: ch.name }));
      fireEvent.click(await screen.findByText("Rename"));
      const name = uniqueName("renamed");
      commitTextEdit(await awaitTextEditingElement(), name);
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText(`Rename channel ${ch.name} to ${name}`);
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Rename"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).name).toBe(name);
        const { source } = await client.arcs.retrieve(program.key);
        expect(source.mode === "text" ? source.text.raw : null).toBe(raw(name));
      });
    });

    it("should show the old name again when the user cancels a rename", async () => {
      const ch = await createVirtualChannel(client);
      await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `func a() f64 {\n    return ${ch.name}\n}` },
        },
      });
      await renderExplorer(await createView("list", { key: { in: [ch.key] } }));
      fireEvent.contextMenu(await screen.findByRole("listitem", { name: ch.name }));
      fireEvent.click(await screen.findByText("Rename"));
      const name = uniqueName("renamed");
      commitTextEdit(await awaitTextEditingElement(), name);
      await screen.findByRole("region", { name: "Text edited to the new name" });
      fireEvent.click(findLastButton("Cancel"));
      const line = await screen.findByRole("listitem", { name: ch.name });
      await waitFor(() => expect(within(line).queryByText(name)).toBeNull());
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    it("should show the channels in the groups under a group that the filter picks", async () => {
      const { outer, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list"));
      fireEvent.click(await screen.findByRole("button", { name: "Filter" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Group" }));
      const picker = await screen.findByRole("dialog", { name: "Groups" });
      fireEvent.change(within(picker).getByPlaceholderText("Search groups..."), {
        target: { value: outer.name },
      });
      fireEvent.click(await within(picker).findByText(outer.name));
      const list = await screen.findByRole("list", { name: "Channels" });
      await waitFor(() =>
        expect(
          within(list)
            .getAllByRole("listitem")
            .map((item) => item.getAttribute("aria-label")),
        ).toEqual([alpha.name, zulu.name]),
      );
    });

    it("should hold its lines in a list named for the channels", async () => {
      const { inner, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      const list = await screen.findByRole("list", { name: "Channels" });
      expect(
        await within(list).findByRole("listitem", { name: alpha.name }),
      ).toBeVisible();
    });

    it("should space the lines so that no line covers the next", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      const first = await screen.findByRole("listitem", { name: alpha.name });
      const second = screen.getByRole("listitem", { name: zulu.name });
      expect(second.getBoundingClientRect().top).toBeGreaterThanOrEqual(
        first.getBoundingClientRect().bottom,
      );
    });

    it("should fold the group path first in a narrow pane, so the name keeps its room", async () => {
      const { outer, inner, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }), {
        width: 400,
      });
      const item = await screen.findByRole("listitem", { name: alpha.name });
      const path = await within(item).findByText(`${outer.name} / ${inner.name}`);
      expect(path).not.toBeVisible();
      expect(within(item).getByText(alpha.name)).toBeVisible();
      expect(within(item).getByText("uint8")).toBeVisible();
    });

    it("should fold the data type in a pane as narrow as the sidebar", async () => {
      const { inner, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }), {
        width: 250,
      });
      const item = await screen.findByRole("listitem", { name: alpha.name });
      expect(within(item).getByText(alpha.name)).toBeVisible();
      expect(within(item).getByText("uint8")).not.toBeVisible();
    });

    it("should narrow the filtered channels to a search", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      await screen.findByRole("listitem", { name: alpha.name });
      fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
        target: { value: zulu.name },
      });
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: alpha.name })).toBeNull(),
      );
      expect(screen.getByRole("listitem", { name: zulu.name })).toBeTruthy();
    });

    it("should show a spinner in the search field while a search reads slowly", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      await screen.findByRole("listitem", { name: alpha.name });
      // A read that the new channels started may still run.
      await waitFor(() => expect(screen.queryByLabelText("Loading")).toBeNull());
      const { release } = holdResponses(client, "/channel/retrieve");
      fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
        target: { value: zulu.name },
      });
      await screen.findByLabelText("Loading");
      release();
      await waitFor(() => expect(screen.queryByLabelText("Loading")).toBeNull());
      expect(screen.queryByRole("listitem", { name: alpha.name })).toBeNull();
    });

    it("should show why a read failed, not the channels of the last read", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("list", { within: [inner.key] }));
      await screen.findByRole("listitem", { name: alpha.name });
      failRequests(
        client,
        (target, req) =>
          target === "/channel/retrieve" && JSON.stringify(req).includes(zulu.name),
        new Error("channel read failed"),
      );
      fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
        target: { value: zulu.name },
      });
      await screen.findByText("Failed to list channels");
      expect(screen.getByText("channel read failed")).toBeTruthy();
      expect(screen.queryByRole("listitem", { name: alpha.name })).toBeNull();
    });
  });

  describe("status", () => {
    it("should show the message and description of a calculation's status", async () => {
      const { output, description } = await createFailedCalculation();
      await renderExplorer(await createView("list"));
      await findLine(output);
      const indicator = await waitFor(() => {
        const icon = screen
          .getByRole("listitem", { name: output.name })
          .querySelector(".lyra-icon--status-concentric");
        assertDefined(icon);
        return icon;
      });
      fireEvent.pointerOver(indicator, { pointerType: "mouse" });
      const tooltip = await screen.findByRole("tooltip");
      await waitFor(() => {
        expect(tooltip.textContent).toContain("Failed to compile calculation");
        expect(tooltip.textContent).toContain(description);
      });
    });

    it("should show a calculated channel with no status to a reader that cannot read the calculation", async () => {
      const { output } = await createFailedCalculation();
      const reader = await createTestClientWithGrants(client, {
        retrieve: [
          channel.TYPE_RESOURCE_ID,
          view.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
      });
      const read = await reader.channels.retrieve(output.key);
      expect(read.payload.calculation).toBeUndefined();
      await renderExplorer(await createView("list"), { viewer: reader });
      const line = await findLine(output);
      await waitFor(() =>
        expect(line.querySelector(".lyra-icon--calculation")).not.toBeNull(),
      );
      expect(line.querySelector(".lyra-icon--status-concentric")).toBeNull();
    });

    it("should show the data type icon left of a calculated channel's name and the calculation icon right of it", async () => {
      const output = await createTestCalculatedChannel(client);
      await renderExplorer(await createView("list"));
      const line = await findLine(output);
      const calculated = await within(line).findByLabelText("Calculated");
      const kind = line.querySelector(".lyra-icon");
      assertDefined(kind);
      expect(kind.classList.contains("lyra-icon--calculation")).toBe(false);
      const name = within(line).getByText(output.name);
      expect(isBefore(kind, name)).toBe(true);
      expect(isBefore(name, calculated)).toBe(true);
    });
  });

  describe("stored view", () => {
    it.each<[string, channel.Where, string, string, string]>([
      [
        "one data type",
        { dataType: { eq: DataType.FLOAT32 } },
        "Data type",
        "is",
        "float32",
      ],
      [
        "two data types",
        { dataType: { in: [DataType.FLOAT32, DataType.UINT8] } },
        "Data type",
        "is any of",
        "float32, uint8",
      ],
      ["virtual channels", { virtual: true }, "Kind", "is", "Virtual"],
      [
        "channels that are not virtual",
        { virtual: false },
        "Kind",
        "is not",
        "Virtual",
      ],
    ])(
      "should show the chip of a stored view that keeps %s",
      async (_, where, name, operator, value) => {
        await renderExplorer(await createView("list", where));
        const remove = await screen.findByRole("button", {
          name: `Remove ${name} filter`,
        });
        await waitFor(() =>
          expect(remove.parentElement?.textContent).toBe(`${name}${operator}${value}`),
        );
      },
    );

    it("should save the layout to the view", async () => {
      const shown = await createView("tree");
      await renderExplorer(shown);
      fireEvent.click(await screen.findByRole("button", { name: /List/ }));
      await waitFor(async () => {
        const saved = await client.views.retrieve({ key: shown.key });
        if (saved.type !== "channel") throw new Error("not a channel view");
        expect(saved.layout).toBe("list");
      });
    });
  });
});
