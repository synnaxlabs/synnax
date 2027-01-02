// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type label, ranger, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { color, TimeRange, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { Analytics } from "@/platform/analytics";
import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";
import {
  createTestLabel,
  createTestLabelName,
  dotColorBeside,
} from "@/platform/label/testutil";
import { Modals } from "@/platform/modals";
import { Range } from "@/platform/range";
import {
  createPlannedTestRange,
  createTestRange,
  createTestRangeName,
} from "@/platform/range/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  openSubmenu,
  renderSuspended,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

/** Renders the menu of the ranges and waits for their items to load. */
const renderMenu = async (
  ranges: ranger.Range[],
  { as = client, analytics }: { as?: Synnax; analytics?: Analytics.Sink } = {},
): Promise<TestStore> => {
  const { wrapper: base, store } = await createConsoleWrapper({ client: as });
  const wrapper = analytics == null ? base : wrapWithSink(base, analytics);
  await renderSuspended(
    <>
      <Range.ContextMenu keys={ranges.map((r) => r.key)} />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  await screen.findByRole("menuitem", { name: "Labels" });
  return store;
};

const searchIn = (dialog: HTMLElement, placeholder: string, term: string): void => {
  fireEvent.change(within(dialog).getByPlaceholderText(placeholder), {
    target: { value: term },
  });
};

const labelsOf = async (rng: ranger.Range): Promise<label.Key[]> =>
  (await client.ranges.retrieve(rng.key)).labels;

const parentOf = async (rng: ranger.Range): Promise<ranger.Key | undefined> =>
  (await client.ranges.retrieve(rng.key)).parent;

/** Two ranges under one parent, at different times in the past. */
const createSiblings = async (): Promise<{
  top: ranger.Range;
  ranges: ranger.Range[];
}> => {
  const top = await createTestRange(client, { name: uniqueName("top") });
  const start = TimeStamp.now().sub(TimeSpan.minutes(2));
  const ranges = await Promise.all(
    [0, 30].map(
      async (offset) =>
        await createTestRange(client, {
          name: uniqueName("moved"),
          timeRange: new TimeRange(
            start.add(TimeSpan.seconds(offset)),
            start.add(TimeSpan.seconds(offset + 10)),
          ),
          parent: top.key,
        }),
    ),
  );
  return { top, ranges };
};

const spanOf = (ranges: ranger.Range[]): TimeRange =>
  TimeRange.merge(...ranges.map((r) => r.timeRange));

/** Waits for the Core to hold a range with the name, and returns it. */
const findCreated = async (name: string): Promise<ranger.Range> =>
  await waitFor(async () => await client.ranges.retrieve(name));

describe("Range.ContextMenu", () => {
  it("should offer nothing but Reload Console with no ranges", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    await renderSuspended(<Range.ContextMenu keys={[]} />, { wrapper });
    await screen.findByRole("menuitem", { name: "Reload Console" });
    expect(screen.queryByRole("menuitem", { name: "Copy" })).toBeNull();
  });

  it("should keep the items of the surface for a deleted range", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    await renderSuspended(
      <Range.ContextMenu keys={[uuid.create()]} primaryMenuItems="Surface items" />,
      { wrapper },
    );
    expect(await screen.findByText("Surface items")).toBeDefined();
    expect(screen.queryByRole("menuitem", { name: "Copy" })).toBeNull();
  });

  describe("replaced items", () => {
    const renderReplaced = async (
      rng: ranger.Range,
      replacedItems?: Range.MenuItemKey[],
    ): Promise<void> => {
      const { wrapper } = await createConsoleWrapper({ client });
      await renderSuspended(
        <Range.ContextMenu keys={[rng.key]} replacedItems={replacedItems} />,
        { wrapper },
      );
      await screen.findByRole("menuitem", { name: "Labels" });
    };

    it("should offer Open and Plot when the surface replaces nothing", async () => {
      await renderReplaced(await createTestRange(client, { name: uniqueName("own") }));
      expect(screen.getByRole("menuitem", { name: "Open" })).toBeTruthy();
      expect(screen.getByRole("menuitem", { name: "Plot" })).toBeTruthy();
    });

    it("should leave out the items the surface replaces", async () => {
      await renderReplaced(
        await createTestRange(client, { name: uniqueName("replaced") }),
        ["open", "plot", "rename"],
      );
      expect(screen.queryByRole("menuitem", { name: "Open" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Plot" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
    });
  });

  it("should rename the range through a dialog when the surface edits no name", async () => {
    const rng = await createTestRange(client);
    await renderMenu([rng]);
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename" }));
    const input = await screen.findByRole("textbox");
    expect(input).toHaveValue(rng.name);
    const name = createTestRangeName(client, "renamed");
    fireEvent.change(input, { target: { value: name } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(async () =>
      expect((await client.ranges.retrieve(rng.key)).name).toBe(name),
    );
  });

  it("should create the child of an ended range with the time of its parent", async () => {
    const rng = await createTestRange(client, { name: uniqueName("ended") });
    await renderMenu([rng]);
    fireEvent.click(screen.getByRole("menuitem", { name: "Start child range" }));
    const name = createTestRangeName(client, "child");
    fireEvent.change(await screen.findByLabelText("Range name"), {
      target: { value: name },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    const child = await findCreated(name);
    expect(child.parent).toBe(rng.key);
    expect(child.timeRange).toEqual(rng.timeRange);
  });

  describe("labels", () => {
    it("should add a label that some ranges hold to all of them, then remove it from all", async () => {
      const lbl = await createTestLabel(client, {
        name: uniqueName("label"),
        color: { type: "fixed", value: "#000000" },
      });
      const held = await createTestRange(client, {
        name: uniqueName("held"),
        labels: [lbl.key],
      });
      const bare = await createTestRange(client, { name: uniqueName("bare") });
      await renderMenu([held, bare]);
      const labels = await openSubmenu("Labels");
      searchIn(labels, "Search labels...", lbl.name);
      fireEvent.click(await within(labels).findByText(lbl.name));
      await waitFor(async () => {
        expect(await labelsOf(held)).toEqual([lbl.key]);
        expect(await labelsOf(bare)).toEqual([lbl.key]);
      });
      fireEvent.click(within(labels).getByText(lbl.name));
      await waitFor(async () => {
        expect(await labelsOf(held)).toEqual([]);
        expect(await labelsOf(bare)).toEqual([]);
      });
    });

    it("should paint each label in its named color", async () => {
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#123456",
      });
      const lbl = await createTestLabel(client, {
        name: uniqueName("label"),
        color: { type: "named", key: named.key },
      });
      const rng = await createTestRange(client, { name: uniqueName("painted") });
      await renderMenu([rng]);
      const labels = await openSubmenu("Labels");
      searchIn(labels, "Search labels...", lbl.name);
      const item = await within(labels).findByText(lbl.name);
      await waitFor(() => expect(dotColorBeside(item)).toBe("#123456"));
    });

    it("should create a label named after the search text and add it to the ranges", async () => {
      const rng = await createTestRange(client, { name: uniqueName("create") });
      await renderMenu([rng]);
      const labels = await openSubmenu("Labels");
      const name = createTestLabelName(client, "created");
      searchIn(labels, "Search labels...", name);
      fireEvent.click(await within(labels).findByText(`Create label "${name}"`));
      expect(screen.queryByRole("menu")).toBeNull();
      const input = await screen.findByPlaceholderText("Label name");
      expect(input).toHaveProperty("value", name);
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create" }));
      });
      const key = await waitFor(async () => {
        const [first] = await labelsOf(rng);
        if (first == null) throw new Error("no label on the range");
        return first;
      });
      expect((await client.labels.retrieve(key)).name).toBe(name);
    });

    it("should open Create label and add the label it creates to every range", async () => {
      const ranges = [
        await createTestRange(client, { name: uniqueName("first") }),
        await createTestRange(client, { name: uniqueName("second") }),
      ];
      await renderMenu(ranges);
      fireEvent.click(within(await openSubmenu("Labels")).getByText("Create label"));
      const name = createTestLabelName(client, "created");
      fireEvent.change(await screen.findByPlaceholderText("Label name"), {
        target: { value: name },
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create" }));
      });
      const key = await waitFor(async () => {
        const [first] = await labelsOf(ranges[0]);
        if (first == null) throw new Error("no label on the range");
        return first;
      });
      expect((await client.labels.retrieve(key)).name).toBe(name);
      await waitFor(async () => expect(await labelsOf(ranges[1])).toEqual([key]));
    });
  });

  describe("parent", () => {
    it("should move the ranges under the picked range", async () => {
      const target = await createTestRange(client, { name: uniqueName("target") });
      const ranges = [
        await createTestRange(client, { name: uniqueName("moved") }),
        await createTestRange(client, { name: uniqueName("moved") }),
      ];
      await renderMenu(ranges);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", target.name);
      fireEvent.click(await within(parent).findByText(target.name));
      await waitFor(async () => {
        for (const r of ranges) expect(await parentOf(r)).toBe(target.key);
      });
    });

    it("should move the ranges to the top level on No parent", async () => {
      const top = await createTestRange(client, { name: uniqueName("top") });
      const child = await createTestRange(client, {
        name: uniqueName("child"),
        parent: top.key,
      });
      await renderMenu([child]);
      fireEvent.click(within(await openSubmenu("Parent")).getByText("No parent"));
      await waitFor(async () => expect(await parentOf(child)).toBeUndefined());
    });

    it("should leave the ranges nested in the ranges out of the list", async () => {
      const token = uniqueName("nested");
      const sibling = await createTestRange(client, { name: `${token} sibling` });
      const self = await createTestRange(client, { name: `${token} self` });
      const child = await createTestRange(client, {
        name: `${token} child`,
        parent: self.key,
      });
      const grandchild = await createTestRange(client, {
        name: `${token} grandchild`,
        parent: child.key,
      });
      await renderMenu([self]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", token);
      await within(parent).findByText(sibling.name);
      expect(within(parent).queryByText(child.name)).toBeNull();
      expect(within(parent).queryByText(grandchild.name)).toBeNull();
    });

    it("should list the other ranges when the nested ranges fill a page", async () => {
      // Far in the future, so the nested ranges sort above `other` and fill a page.
      const start = TimeStamp.now().add(TimeSpan.days(36500));
      const at = (offset: number) => {
        const from = start.add(TimeSpan.microseconds(offset));
        return { timeRange: new TimeRange(from, from.add(TimeSpan.microseconds(1))) };
      };
      const other = await createTestRange(client, {
        name: uniqueName("other"),
        ...at(-1),
      });
      const self = await createTestRange(client, {
        name: uniqueName("self"),
        ...at(0),
      });
      await client.ranges.create(
        Array.from({ length: 60 }, (_, i) => ({
          name: uniqueName("nested"),
          parent: self.key,
          ...at(i + 1),
        })),
      );
      await renderMenu([self]);
      const parent = await openSubmenu("Parent");
      expect(await within(parent).findByText(other.name)).toBeDefined();
    });

    it("should list the shared parent once, pinned at the top", async () => {
      const token = uniqueName("shared");
      const top = await createTestRange(client, { name: `${token} top` });
      const other = await createTestRange(client, { name: `${token} other` });
      const child = await createTestRange(client, {
        name: `${token} child`,
        parent: top.key,
      });
      await renderMenu([child]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", token);
      await within(parent).findByText(other.name);
      expect(within(parent).getAllByText(top.name)).toHaveLength(1);
    });

    it("should leave the ranges themselves out of the list", async () => {
      const token = uniqueName("self");
      const sibling = await createTestRange(client, { name: `${token} sibling` });
      const self = await createTestRange(client, { name: `${token} self` });
      await renderMenu([self]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", token);
      await within(parent).findByText(sibling.name);
      expect(within(parent).queryByText(self.name)).toBeNull();
    });

    it("should list the current parent once", async () => {
      const token = uniqueName("current");
      const top = await createTestRange(client, { name: `${token} top` });
      const sibling = await createTestRange(client, { name: `${token} sibling` });
      const child = await createTestRange(client, {
        name: uniqueName("child"),
        parent: top.key,
      });
      await renderMenu([child]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", token);
      await within(parent).findByText(sibling.name);
      expect(within(parent).getAllByText(top.name)).toHaveLength(1);
    });

    it("should hide Create range while the search matches the current parent", async () => {
      const top = await createTestRange(client, { name: uniqueName("top") });
      const child = await createTestRange(client, {
        name: uniqueName("child"),
        parent: top.key,
      });
      await renderMenu([child]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", top.name);
      expect(within(parent).getByText(top.name)).toBeTruthy();
      expect(within(parent).queryByText(/^Create range/)).toBeNull();
    });

    it("should list Create range above No parent under the divider", async () => {
      await renderMenu([await createTestRange(client, { name: uniqueName("order") })]);
      const options = within(await openSubmenu("Parent")).getAllByRole("option");
      expect(options.slice(-2).map((o) => o.textContent)).toEqual([
        "Create range",
        "No parent",
      ]);
    });

    it("should create a range from the search text that covers the ranges and holds them", async () => {
      const { top, ranges } = await createSiblings();
      await renderMenu(ranges);
      const parent = await openSubmenu("Parent");
      const name = createTestRangeName(client, "group");
      searchIn(parent, "Set parent...", name);
      fireEvent.click(await within(parent).findByText(`Create range "${name}"`));
      const created = await findCreated(name);
      await waitFor(async () => {
        for (const r of ranges) expect(await parentOf(r)).toBe(created.key);
      });
      expect(created.timeRange.equals(spanOf(ranges))).toBe(true);
      expect(await parentOf(created)).toBe(top.key);
    });

    it("should cover only the ranges that started when a planned range is in the set", async () => {
      const {
        ranges: [started],
      } = await createSiblings();
      const planned = await createPlannedTestRange(client, uniqueName("planned"));
      await renderMenu([started, planned]);
      const parent = await openSubmenu("Parent");
      const name = createTestRangeName(client, "group");
      searchIn(parent, "Set parent...", name);
      fireEvent.click(await within(parent).findByText(`Create range "${name}"`));
      const created = await findCreated(name);
      expect(created.timeRange.equals(started.timeRange)).toBe(true);
    });

    it("should create a range at the top level for ranges with different parents", async () => {
      const {
        ranges: [nested],
      } = await createSiblings();
      const loose = await createTestRange(client, { name: uniqueName("loose") });
      await renderMenu([nested, loose]);
      const parent = await openSubmenu("Parent");
      const name = createTestRangeName(client, "group");
      searchIn(parent, "Set parent...", name);
      fireEvent.click(await within(parent).findByText(`Create range "${name}"`));
      const created = await findCreated(name);
      await waitFor(async () => {
        for (const r of [nested, loose]) expect(await parentOf(r)).toBe(created.key);
      });
      expect(await parentOf(created)).toBeUndefined();
    });

    it("should report a range created from the search text", async () => {
      const analytics = createTestSink();
      await renderMenu([await createTestRange(client, { name: uniqueName("moved") })], {
        analytics,
      });
      const parent = await openSubmenu("Parent");
      const name = createTestRangeName(client, "group");
      searchIn(parent, "Set parent...", name);
      fireEvent.click(await within(parent).findByText(`Create range "${name}"`));
      await waitFor(() =>
        expect(analytics.capture).toHaveBeenCalledWith("range_created", {}),
      );
    });

    it("should hide Create range while the search matches a range name in any case", async () => {
      const target = await createTestRange(client, { name: uniqueName("named") });
      await renderMenu([await createTestRange(client, { name: uniqueName("moved") })]);
      const parent = await openSubmenu("Parent");
      searchIn(parent, "Set parent...", target.name.toUpperCase());
      await within(parent).findByText(target.name);
      expect(within(parent).queryByText(/^Create range/)).toBeNull();
    });

    it("should open Create range over the ranges and move them into the range it creates", async () => {
      const { top, ranges } = await createSiblings();
      await renderMenu(ranges);
      fireEvent.click(within(await openSubmenu("Parent")).getByText("Create range"));
      const name = createTestRangeName(client, "group");
      fireEvent.change(await screen.findByPlaceholderText("Range name"), {
        target: { value: name },
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create" }));
      });
      const created = await findCreated(name);
      await waitFor(async () => {
        for (const r of ranges) expect(await parentOf(r)).toBe(created.key);
      });
      expect(created.timeRange.equals(spanOf(ranges))).toBe(true);
      expect(await parentOf(created)).toBe(top.key);
    });

    it("should withhold Create range from a subject who cannot create ranges", async () => {
      const rng = await createTestRange(client, { name: uniqueName("guarded") });
      const as = await createTestClientWithGrants(client, {
        retrieve: [ranger.TYPE_RESOURCE_ID],
        update: [ranger.TYPE_RESOURCE_ID],
      });
      await renderMenu([rng], { as });
      const parent = await openSubmenu("Parent");
      within(parent).getByText("No parent");
      expect(within(parent).queryByText("Create range")).toBeNull();
    });
  });

  describe("color", () => {
    it("should set the color of every range when the submenu closes", async () => {
      const ranges = [
        await createTestRange(client, { name: uniqueName("colored") }),
        await createTestRange(client, { name: uniqueName("colored") }),
      ];
      await renderMenu(ranges);
      const dialog = await openSubmenu("Color");
      fireEvent.click(await within(dialog).findByText("Custom"));
      fireEvent.change(within(dialog).getByLabelText("Hex"), {
        target: { value: "0000ff" },
      });
      fireEvent.keyDown(dialog, { key: "ArrowLeft" });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Color" })).toBeNull(),
      );
      await waitFor(async () => {
        for (const r of ranges) {
          const { color: stored } = await client.ranges.retrieve(r.key);
          expect(stored).toEqual({ type: "fixed", value: color.construct("#0000ff") });
        }
      });
    });

    it("should link every range to a named color picked from a palette", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: uniqueName("palette"),
      });
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#00ff00",
        group: palette.key,
      });
      const ranges = [
        await createTestRange(client, { name: uniqueName("linked") }),
        await createTestRange(client, { name: uniqueName("linked") }),
      ];
      await renderMenu(ranges);
      const dialog = await openSubmenu("Color");
      const swatch = await within(dialog).findByRole("button", { name: named.name });
      fireEvent.click(swatch);
      fireEvent.keyDown(swatch, { key: "ArrowLeft" });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Color" })).toBeNull(),
      );
      await waitFor(async () => {
        for (const r of ranges) {
          const { color: stored } = await client.ranges.retrieve(r.key);
          expect(stored).toEqual({ type: "named", key: named.key });
        }
      });
    });

    it("should create a named color from a palette and commit once on close", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: uniqueName("palette"),
      });
      const ranges = [
        await createTestRange(client, { name: uniqueName("created") }),
        await createTestRange(client, { name: uniqueName("created") }),
      ];
      await renderMenu(ranges);
      const dialog = await openSubmenu("Color");
      fireEvent.click(
        await within(dialog).findByRole("button", {
          name: `Create a color in ${palette.name}`,
        }),
      );
      const name = uniqueName("color");
      const input = await within(dialog).findByRole("textbox", { name: /^Name/ });
      fireEvent.change(input, { target: { value: name } });
      fireEvent.keyDown(input, { key: "Enter" });
      await waitFor(() =>
        expect(within(dialog).queryByRole("textbox", { name: /^Name/ })).toBeNull(),
      );
      const swatch = within(dialog).getByRole("button", { name });
      for (const r of ranges)
        expect((await client.ranges.retrieve(r.key)).color).toBeUndefined();
      fireEvent.keyDown(swatch, { key: "ArrowLeft" });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Color" })).toBeNull(),
      );
      await waitFor(async () => {
        for (const r of ranges) {
          const { color: stored } = await client.ranges.retrieve(r.key);
          if (stored?.type !== "named") throw new Error("the range is not linked");
          const created = await client.colors.retrieve(stored.key);
          expect(created.name).toBe(name);
          expect(created.group).toBe(palette.key);
        }
      });
    });
  });

  describe("color swatch menu", () => {
    it("should edit a named color inside the submenu and leave the range", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: uniqueName("palette"),
      });
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#00ff00",
        group: palette.key,
      });
      const rng = await createTestRange(client, { name: uniqueName("edited") });
      await renderMenu([rng]);
      const dialog = await openSubmenu("Color");
      fireEvent.contextMenu(
        await within(dialog).findByRole("button", { name: named.name }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Edit" }));
      const view = await within(dialog).findByRole("group", { name: "Edit color" });
      fireEvent.change(await within(view).findByLabelText("Hex"), {
        target: { value: "0000ff" },
      });
      await waitFor(async () => {
        const { light } = await client.colors.retrieve(named.key);
        expect(color.hex(light)).toBe("#0000ff");
      });
      expect((await client.ranges.retrieve(rng.key)).color).toBeUndefined();
    });
  });

  describe("download", () => {
    it("should open the download dialog on the time range of every range", async () => {
      const at = (month: number) =>
        new TimeRange(
          new TimeStamp(new Date(2020, month, 5, 12)),
          new TimeStamp(new Date(2020, month, 5, 13)),
        );
      const ranges = [
        await createTestRange(client, { name: uniqueName("csv"), timeRange: at(6) }),
        await createTestRange(client, { name: uniqueName("csv"), timeRange: at(2) }),
      ];
      await renderMenu(ranges);
      fireEvent.click(screen.getByRole("menuitem", { name: "Download data" }));
      const dialog = await findDownloadDialog();
      for (const { name } of ranges)
        await within(dialog).findByRole("button", { name: `Leave out ${name}` });
    });
  });

  describe("delete data", () => {
    it("should open the dialog on the time of the range", async () => {
      const rng = await createTestRange(client);
      await renderMenu([rng]);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Delete data" }));
      const dialog = await screen.findByRole("dialog");
      const picker = await within(dialog).findByRole("button", {
        name: `Range ${rng.name}`,
      });
      expect(picker).toBeTruthy();
    });

    it("should not offer to delete the data of two ranges at once", async () => {
      const [one, a, b] = await Promise.all([
        createTestRange(client),
        createTestRange(client),
        createTestRange(client),
      ]);
      await renderMenu([one]);
      expect(await screen.findByRole("menuitem", { name: "Delete data" })).toBeTruthy();
      cleanup();
      await renderMenu([a, b]);
      await screen.findByRole("menuitem", { name: "Compare" });
      expect(screen.queryByRole("menuitem", { name: "Delete data" })).toBeNull();
    });
  });

  describe("compare", () => {
    it("should not offer Compare for one range", async () => {
      await renderMenu([await createTestRange(client)]);
      await screen.findByRole("menuitem", { name: "Plot" });
      expect(screen.queryByRole("menuitem", { name: "Compare" })).toBeNull();
    });

    it("should open a relative plot of the ranges on Compare", async () => {
      const a = await createTestRange(client, { name: uniqueName("compared") });
      const b = await createTestRange(client, { name: uniqueName("compared") });
      const store = await renderMenu([a, b]);
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Compare" }));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      await waitFor(async () => {
        const plot = await client.linePlots.retrieve(tab.resource.key);
        expect(plot.name).toEqual(`Compare ${a.name} and ${b.name}`);
        expect(plot.axes.x1.kind).toEqual({ type: "time", mode: "relative" });
        expect(plot.ranges).toEqual([
          expect.objectContaining({ variant: "key", key: a.key }),
          expect.objectContaining({ variant: "key", key: b.key }),
        ]);
      });
    });
  });

  describe("copy", () => {
    it("should offer no time range for a range planned with no times", async () => {
      const planned = await createPlannedTestRange(client, uniqueName("planned"));
      await renderMenu([planned]);
      const copy = await openSubmenu("Copy");
      within(copy).getByRole("menuitem", { name: "Name" });
      expect(within(copy).queryByRole("menuitem", { name: "Time range" })).toBeNull();
    });

    it("should copy the names of every range, one per line", async () => {
      const writeText = stubClipboardWriteText();
      const ranges = [
        await createTestRange(client, { name: uniqueName("copied") }),
        await createTestRange(client, { name: uniqueName("copied") }),
      ];
      await renderMenu(ranges);
      const copy = await openSubmenu("Copy");
      fireEvent.click(within(copy).getByRole("menuitem", { name: "Names" }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
      expect(writeText.mock.calls[0][0].split("\n").sort()).toEqual(
        ranges.map((r) => r.name).sort(),
      );
    });
  });
});
