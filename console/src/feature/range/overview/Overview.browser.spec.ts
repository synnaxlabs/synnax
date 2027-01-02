// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  label,
  lineplot,
  panel,
  project,
  query,
  ranger,
  type Synnax,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Ranger } from "@synnaxlabs/pluto";
import { color, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import {
  createElement,
  type DragEvent,
  type PropsWithChildren,
  type ReactElement,
} from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Range } from "@/feature/range";
import { preloadOverview, renderOverview } from "@/feature/range/overview/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { createTestLabel } from "@/platform/label/testutil";
import {
  createTestRange,
  createTestRangeName,
  rangeColorBeside,
} from "@/platform/range/testutil";
import {
  centerOf,
  createTestClientWithGrants,
  findTagCloseButton,
  getCaret,
  type Grants,
  HaulProvider,
  openSubmenu,
  pickOption,
  queryIconButton,
  resolveFocusedTab,
  textLeftOf,
} from "@/testutil";

const client = createTestClient();

await preloadOverview();

const TAB = Range.Overview.TABS[ranger.TYPE_RESOURCE_ID.type];

const createChild = async (parent: ranger.Range): Promise<ranger.Range> =>
  await createTestRange(client, { name: uniqueName("child"), parent: parent.key });

// The change stream needs the read of channels.
const READS = [
  channel.TYPE_RESOURCE_ID,
  ranger.TYPE_RESOURCE_ID,
  label.TYPE_RESOURCE_ID,
  panel.TYPE_RESOURCE_ID,
  project.TYPE_RESOURCE_ID,
  lineplot.TYPE_RESOURCE_ID,
];

/** Creates a range under the parent that starts at the start and runs one second. */
const createChildAt = async (
  parent: ranger.Range,
  start: TimeStamp,
): Promise<ranger.Range> =>
  await createTestRange(client, {
    name: uniqueName("child"),
    timeRange: new TimeRange(start, start.add(TimeSpan.seconds(1))),
    parent: parent.key,
  });

describe("range/overview", () => {
  describe("header", () => {
    it("should rename the range on the Core once the name loses focus", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      const name = await screen.findByDisplayValue(rng.name);
      const renamed = uniqueName("renamed");
      fireEvent.change(name, { target: { value: renamed } });
      fireEvent.blur(name);
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).name).toBe(renamed),
      );
    });

    it("should keep the name when the edit leaves only spaces", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      const name = await screen.findByDisplayValue(rng.name);
      fireEvent.change(name, { target: { value: "   " } });
      fireEvent.blur(name);
      expect(name).toHaveProperty("value", rng.name);
    });

    it("should add a picked label to the range", async () => {
      const rng = await createTestRange(client);
      const lbl = await createTestLabel(client, {
        name: uniqueName("label"),
        color: { type: "fixed", value: "#FF0000" },
      });
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Labels" }));
      await pickOption(lbl.name, "Search labels...");
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).labels).toEqual([lbl.key]),
      );
    });

    it("should remove a label when its tag closes", async () => {
      const rng = await createTestRange(client);
      const [removed, kept] = await Promise.all([
        createTestLabel(client, {
          name: uniqueName("removed"),
          color: { type: "fixed", value: "#FF0000" },
        }),
        createTestLabel(client, {
          name: uniqueName("kept"),
          color: { type: "fixed", value: "#00FF00" },
        }),
      ]);
      await client.ranges.editLabels(rng.key, { added: [removed.key, kept.key] });
      await renderOverview(rng.key);
      await screen.findByText(removed.name);
      fireEvent.click(findTagCloseButton(removed.name));
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).labels).toEqual([kept.key]),
      );
    });

    it("should show the ranges above as crumbs and open one on click", async () => {
      const top = await createTestRange(client);
      const parent = await createChild(top);
      const rng = await createChild(parent);
      const { store } = await renderOverview(rng.key);
      await screen.findByRole("button", { name: parent.name });
      await screen.findByRole("button", { name: top.name });
      const crumbs = screen
        .getAllByRole("button")
        .filter((el) => [top.name, parent.name].includes(el.textContent ?? ""));
      expect(crumbs.map((el) => el.textContent)).toEqual([top.name, parent.name]);
      fireEvent.click(screen.getByRole("button", { name: parent.name }));
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) => t.variant === "resource" && t.resource.key === parent.key,
      );
      if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
      expect(tab.resource).toEqual(ranger.resourceID(parent.key));
    });

    it("should paint a crumb in the named color of its range", async () => {
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#123456",
      });
      const top = await createTestRange(client, {
        color: { type: "named", key: named.key },
      });
      const rng = await createChild(top);
      await renderOverview(rng.key);
      const crumb = await screen.findByRole("button", { name: top.name });
      await waitFor(() => expect(rangeColorBeside(crumb)).toBe("#123456"));
    });

    it("should open the range menu from its button and close it on a pick", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "More" }));
      const menu = await screen.findByRole("dialog", { name: "Range actions" });
      fireEvent.click(
        await within(menu).findByRole("menuitem", { name: "Download data" }),
      );
      const dialog = await findDownloadDialog();
      await within(dialog).findByRole("button", { name: `Range ${rng.name}` });
      expect(screen.queryByRole("menuitem")).toBeNull();
    });

    it.each(["the button", "a right click"])(
      "should select the name for Rename from %s",
      async (from) => {
        const rng = await createTestRange(client);
        await renderOverview(rng.key);
        if (from === "the button")
          fireEvent.click(await screen.findByRole("button", { name: "More" }));
        else
          fireEvent.contextMenu(
            await screen.findByRole("button", { name: "Metadata" }),
          );
        fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
        await waitFor(() => expect(screen.queryByRole("menuitem")).toBeNull());
        const input = screen.getByDisplayValue<HTMLInputElement>(rng.name);
        expect(input).toHaveFocus();
        expect(input.selectionStart).toBe(0);
        expect(input.selectionEnd).toBe(rng.name.length);
      },
    );

    it("should rename a parent through a dialog", async () => {
      const top = await createTestRange(client);
      const rng = await createChild(top);
      await renderOverview(rng.key);
      fireEvent.contextMenu(await screen.findByRole("button", { name: top.name }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
      expect(await screen.findByDisplayValue(top.name)).toHaveFocus();
      screen.getByRole("button", { name: "Save" });
    });

    it("should copy a link to the range from the submenu of its button", async () => {
      const writeText = stubClipboardWriteText();
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "More" }));
      fireEvent.click(within(await openSubmenu("Copy")).getByText("Link"));
      await waitFor(() =>
        expect(writeText).toHaveBeenLastCalledWith(
          expect.stringContaining(`?type=range&key=${rng.key}`),
        ),
      );
      await waitFor(() => expect(screen.queryByRole("menuitem")).toBeNull());
    });

    it("should open the range menu on a right click, less what the header shows", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      fireEvent.contextMenu(await screen.findByRole("button", { name: "Metadata" }));
      await screen.findByRole("menuitem", { name: "Download data" });
      expect(screen.queryByRole("menuitem", { name: "Open" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Plot" })).toBeNull();
    });

    it("should open only the menu of a child on a right click on the child", async () => {
      const rng = await createTestRange(client);
      const child = await createChild(rng);
      await renderOverview(rng.key);
      fireEvent.contextMenu(await screen.findByText(child.name));
      await screen.findByRole("menuitem", { name: "Open" });
      expect(screen.getAllByRole("menuitem", { name: "Download data" })).toHaveLength(
        1,
      );
    });

    it("should open the menu of a parent on a right click on its crumb", async () => {
      const top = await createTestRange(client);
      const rng = await createChild(top);
      const { store } = await renderOverview(rng.key);
      fireEvent.contextMenu(await screen.findByRole("button", { name: top.name }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Open" }));
      await resolveFocusedTab(
        store,
        client,
        (t) => t.variant === "resource" && t.resource.key === top.key,
      );
    });

    it("should change the parent beside its crumb", async () => {
      const [top, next] = await Promise.all([
        createTestRange(client),
        createTestRange(client),
      ]);
      const rng = await createChild(top);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Set parent" }));
      await pickOption(next.name, "Set parent...");
      await screen.findByRole("button", { name: next.name });
      expect(screen.queryByRole("button", { name: top.name })).toBeNull();
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).parent).toBe(next.key),
      );
    });

    it("should read the ranges nested in the range only once the picker opens", async () => {
      const watch = vi.spyOn(client.ranges, "watch");
      const readsNested = (): boolean =>
        watch.mock.calls.some(([query]) => JSON.stringify(query).includes("ancestors"));
      const rng = await createTestRange(client);
      await renderOverview(rng.key, client);
      const trigger = await screen.findByRole("button", { name: "Parent" });
      expect(watch).toHaveBeenCalled();
      expect(readsNested()).toBe(false);
      fireEvent.click(trigger);
      await screen.findByPlaceholderText("Set parent...");
      expect(readsNested()).toBe(true);
    });

    it("should set a parent on a range that has none", async () => {
      const [rng, top] = await Promise.all([
        createTestRange(client),
        createTestRange(client),
      ]);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Parent" }));
      await pickOption(top.name, "Set parent...");
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).parent).toBe(top.key),
      );
    });

    it("should keep the space of the caret that changes the parent while it hides", async () => {
      const top = await createTestRange(client);
      const rng = await createChild(top);
      await renderOverview(rng.key);
      const caret = await screen.findByRole("button", { name: "Set parent" });
      // The name comes with a later read and moves the caret.
      const crumb = await screen.findByRole("button", { name: top.name });
      const opacity = (): string => getComputedStyle(caret).opacity;
      const hidden = caret.getBoundingClientRect();
      const name = crumb.getBoundingClientRect();
      expect(opacity()).toBe("0");
      expect(hidden.width).toBeGreaterThan(0);
      fireEvent.click(caret);
      await waitFor(() => expect(opacity()).toBe("1"));
      expect(caret.getBoundingClientRect()).toEqual(hidden);
      expect(crumb.getBoundingClientRect()).toEqual(name);
    });

    it("should set the color of the range from its swatch", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      // The swatch opens a picker only once the edit grant loads.
      fireEvent.click(
        await screen.findByRole("button", { name: "Color", expanded: false }),
      );
      // A range with no color opens the picker on its palettes.
      fireEvent.click(await screen.findByText("Custom"));
      const hex = await screen.findByLabelText("Hex");
      fireEvent.change(hex, { target: { value: "123456" } });
      // The first Escape leaves the field, and the second closes the picker.
      fireEvent.keyDown(hex, { key: "Escape", code: "Escape" });
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(async () => {
        const { color: stored } = await client.ranges.retrieve(rng.key);
        expect(stored).toEqual({ type: "fixed", value: color.construct("#123456") });
      });
    });
  });

  describe("metadata", () => {
    it("should add a pair from the add line of the empty section", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Metadata" }));
      fireEvent.change(await screen.findByPlaceholderText("Key"), {
        target: { value: "operator" },
      });
      const value = screen.getByPlaceholderText("Value");
      fireEvent.change(value, { target: { value: "ada" } });
      fireEvent.keyDown(value, { key: "Enter" });
      await waitFor(() => expect(screen.queryByPlaceholderText("Key")).toBeNull());
      expect(screen.getByText("operator")).toBeTruthy();
      expect(screen.getByDisplayValue("ada")).toBeTruthy();
      expect(await rng.metadata.get("operator")).toBe("ada");
    });

    it("should mark a blank key and keep the draft open on Enter", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Metadata" }));
      const value = await screen.findByPlaceholderText("Value");
      fireEvent.change(value, { target: { value: "ada" } });
      fireEvent.keyDown(value, { key: "Enter" });
      const key = screen.getByPlaceholderText("Key");
      await screen.findByText("Key is required");
      expect(key.getAttribute("aria-invalid")).toBe("true");
      expect(await rng.metadata.list()).toEqual({});
    });

    it("should say under the key that it exists until it changes", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      await screen.findByDisplayValue("ada");
      fireEvent.click(screen.getByRole("button", { name: "Add metadata" }));
      const key = await screen.findByPlaceholderText("Key");
      const controls = [
        key,
        ...screen.getAllByPlaceholderText("Value").slice(-1),
        screen.getByRole("button", { name: "Save" }),
      ];
      const centers = (): number[] =>
        controls.map((el) => {
          const { top, height } = el.getBoundingClientRect();
          return top + height / 2;
        });
      const before = centers();
      for (const center of before) expect(center).toBeCloseTo(before[0], 0);
      fireEvent.change(key, { target: { value: "operator" } });
      fireEvent.keyDown(key, { key: "Enter" });
      const text = "operator already exists";
      const help = await screen.findByText(text);
      expect(key.getAttribute("aria-invalid")).toBe("true");
      expect(key.getAttribute("aria-describedby")).toBe(help.id);
      expect(help.closest("[aria-live=polite]")).not.toBeNull();
      expect(centers()).toEqual(before);
      expect(await rng.metadata.list()).toEqual({ operator: "ada" });
      fireEvent.change(key, { target: { value: "pilot" } });
      expect(screen.queryByText(text)).toBeNull();
    });

    it("should save an edited value", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      const input = await screen.findByDisplayValue("ada");
      fireEvent.change(input, { target: { value: "grace" } });
      fireEvent.blur(input);
      await waitFor(async () =>
        expect(await rng.metadata.get("operator")).toBe("grace"),
      );
    });

    it("should keep a value that another client sets while the value has focus", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      const input = await screen.findByDisplayValue("ada");
      fireEvent.focus(input);
      await rng.metadata.set("operator", "grace");
      // The changes land in order, so the second pair shows that the first landed.
      await rng.metadata.create("shift", "night");
      await screen.findByDisplayValue("night");
      fireEvent.blur(input);
      await screen.findByDisplayValue("grace");
      expect(await rng.metadata.get("operator")).toBe("grace");
    });

    it("should collapse the section on its title and open it again on an action", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      await screen.findByDisplayValue("ada");
      fireEvent.click(screen.getByRole("button", { name: /Metadata/, expanded: true }));
      await waitFor(() => expect(screen.queryByDisplayValue("ada")).toBeNull());
      fireEvent.click(screen.getByRole("button", { name: "Add metadata" }));
      await screen.findByDisplayValue("ada");
      expect(screen.getByPlaceholderText("Key")).toBeTruthy();
    });

    it("should remove a pair", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      await screen.findByDisplayValue("ada");
      fireEvent.click(screen.getByRole("button", { name: "Remove" }));
      await waitFor(() => expect(screen.queryByDisplayValue("ada")).toBeNull());
      await waitFor(async () => expect(await rng.metadata.list()).toEqual({}));
    });

    it("should drop a pair that another client deletes", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      await renderOverview(rng.key);
      await screen.findByDisplayValue("ada");
      const other = await createTestClient().ranges.retrieve(rng.key);
      // A pair created from another client shows that the stream is live.
      await other.metadata.create("shift", "night");
      await screen.findByDisplayValue("night");
      await other.metadata.delete("operator");
      await waitFor(() => expect(screen.queryByDisplayValue("ada")).toBeNull());
      expect(screen.getByDisplayValue("night")).toBeTruthy();
    });

    it("should show a pair that another client creates", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      await screen.findByRole("button", { name: "Metadata" });
      const other = await createTestClient().ranges.retrieve(rng.key);
      await other.metadata.create("operator", "ada");
      await screen.findByDisplayValue("ada");
    });
  });

  describe("children", () => {
    const caret = (child: ranger.Range): Element | null =>
      screen
        .getByRole("listitem", { name: child.name })
        .querySelector(".console-range-item__caret");

    it("should put the caret of the box before its icon and title", async () => {
      const rng = await createTestRange(client);
      await createChild(rng);
      await renderOverview(rng.key);
      const box = await screen.findByRole("button", { name: "Child ranges" });
      const [first, second] = box.querySelectorAll("svg");
      expect(getCaret(box)).toBe(first);
      expect(centerOf(second)).toBeLessThan(
        textLeftOf(within(box).getByText("Child ranges")),
      );
    });

    it("should drop the caret space when no child range has children", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      const child = await createChild(rng);
      await screen.findByRole("listitem", { name: child.name });
      expect(caret(child)).toBeNull();
    });

    it("should bring the caret space back once a child range gets a child", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      const parent = await createChild(rng);
      const leaf = await createChild(rng);
      await screen.findByRole("listitem", { name: leaf.name });
      expect(caret(leaf)).toBeNull();
      await createChild(parent);
      await waitFor(() => expect(caret(leaf)).not.toBeNull());
      expect(caret(parent)).not.toBeNull();
    });

    it("should show the children of a range that has not started on a timeline", async () => {
      const now = TimeStamp.now();
      const parent = await createTestRange(client, {
        name: uniqueName("planned"),
        timeRange: new TimeRange(now.add(TimeSpan.days(3)), TimeStamp.MAX),
      });
      const child = await createChildAt(parent, now);
      await renderOverview(parent.key, createTestClient());
      await screen.findByRole("listitem", { name: child.name });
      expect(screen.getByRole("button", { name: "Now" })).toBeTruthy();
    });

    it("should create the child of an ended range with the time of its parent", async () => {
      const parent = await createTestRange(client);
      await renderOverview(parent.key);
      fireEvent.click(await screen.findByRole("button", { name: "Child range" }));
      const name = createTestRangeName(client, "child");
      fireEvent.change(await screen.findByLabelText("Range name"), {
        target: { value: name },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Create" }));
      const child = await waitFor(async () => await client.ranges.retrieve(name));
      expect(child.parent).toBe(parent.key);
      expect(child.timeRange).toEqual(parent.timeRange);
    });

    it("should create the next child after the last child of an ended range", async () => {
      const start = new TimeStamp(new Date(2026, 2, 2, 13));
      const middle = start.add(TimeSpan.HOUR);
      const timeRange = start.spanRange(TimeSpan.hours(2));
      const { key } = await createTestRange(client, { timeRange });
      await createTestRange(client, {
        parent: key,
        timeRange: new TimeRange(start, middle),
      });
      await renderOverview(key);
      fireEvent.click(
        await screen.findByRole("button", { name: "Create child range" }),
      );
      const name = createTestRangeName(client, "child");
      fireEvent.change(await screen.findByLabelText("Range name"), {
        target: { value: name },
      });
      await screen.findByRole("button", { name: /^Start, .*14:00$/ });
      fireEvent.click(await screen.findByRole("button", { name: "Create" }));
      const child = await waitFor(async () => await client.ranges.retrieve(name));
      expect(child.parent).toBe(key);
      expect(child.timeRange).toEqual(new TimeRange(middle, timeRange.end));
    });

    it("should list the children of an open child newest first in the tree", async () => {
      const end = TimeStamp.now();
      const parent = await createTestRange(client, {
        name: uniqueName("campaign"),
        timeRange: new TimeRange(end.sub(TimeSpan.days(2)), end),
      });
      const child = await createChildAt(parent, end.sub(TimeSpan.hours(2)));
      const older = await createChildAt(child, end.sub(TimeSpan.hours(2)));
      const newer = await createChildAt(child, end.sub(TimeSpan.hours(1)));
      // A fresh client reads that the parent has children.
      await renderOverview(parent.key, createTestClient());
      const item = await screen.findByRole("listitem", { name: child.name });
      fireEvent.click(await within(item).findByRole("button", { name: "Expand" }));
      await screen.findByRole("listitem", { name: older.name });
      const names = screen
        .getAllByRole("listitem")
        .map((el) => el.getAttribute("aria-label"));
      expect(names).toEqual([child.name, newer.name, older.name]);
    });
  });

  describe("drop", () => {
    const row = (r: ranger.Range): HTMLElement =>
      screen.getByRole("listitem", { name: r.name });
    const section = (): HTMLElement =>
      screen.getByRole("group", { name: "Child ranges" });
    const drag = (r: ranger.Range): boolean =>
      fireEvent.dragStart(row(r), { dataTransfer: new DataTransfer() });
    const readParent = async (r: ranger.Range): Promise<ranger.Key | undefined> =>
      (await client.ranges.retrieve(r.key)).parent;

    it("should make a range dropped on the section a child of the range", async () => {
      const rng = await createTestRange(client);
      const child = await createChild(rng);
      const grandchild = await createChild(child);
      await renderOverview(rng.key, createTestClient());
      fireEvent.click(
        await within(
          await screen.findByRole("listitem", { name: child.name }),
        ).findByRole("button", { name: "Expand" }),
      );
      await screen.findByRole("listitem", { name: grandchild.name });
      drag(grandchild);
      await waitFor(() => expect(section().hasAttribute("data-droppable")).toBe(true));
      fireEvent.drop(section(), { dataTransfer: new DataTransfer() });
      await waitFor(async () => expect(await readParent(grandchild)).toBe(rng.key));
    });

    it("should keep a range dropped on a row that refuses it", async () => {
      const rng = await createTestRange(client);
      const child = await createChild(rng);
      const grandchild = await createChild(child);
      await renderOverview(rng.key, createTestClient());
      fireEvent.click(
        await within(
          await screen.findByRole("listitem", { name: child.name }),
        ).findByRole("button", { name: "Expand" }),
      );
      await screen.findByRole("listitem", { name: grandchild.name });
      drag(grandchild);
      await waitFor(() => expect(section().hasAttribute("data-droppable")).toBe(true));
      fireEvent.dragEnter(row(child));
      expect(section().hasAttribute("data-drag-over")).toBe(false);
      fireEvent.drop(row(child), { dataTransfer: new DataTransfer() });
      fireEvent.dragEnd(row(grandchild), { dataTransfer: new DataTransfer() });
      await act(async () => {});
      expect(await readParent(grandchild)).toBe(child.key);
    });

    it("should refuse a drop on the section of a child of the range", async () => {
      const rng = await createTestRange(client);
      const first = await createChild(rng);
      const second = await createChild(rng);
      await renderOverview(rng.key, createTestClient());
      await screen.findByRole("listitem", { name: second.name });
      drag(first);
      // Once the sibling takes the drag, the refusal of the section has loaded.
      await waitFor(() =>
        expect(row(second).hasAttribute("data-droppable")).toBe(true),
      );
      expect(section().hasAttribute("data-droppable")).toBe(false);
    });

    it("should make a range dropped on a child a child of that child", async () => {
      const rng = await createTestRange(client);
      const first = await createChild(rng);
      const second = await createChild(rng);
      await renderOverview(rng.key, createTestClient());
      await screen.findByRole("listitem", { name: second.name });
      drag(first);
      await waitFor(() =>
        expect(row(second).hasAttribute("data-droppable")).toBe(true),
      );
      fireEvent.drop(row(second), { dataTransfer: new DataTransfer() });
      await waitFor(async () => expect(await readParent(first)).toBe(second.key));
    });

    it("should drop the caret of a child whose last child moves to the section", async () => {
      const rng = await createTestRange(client);
      const child = await createChild(rng);
      const grandchild = await createChild(child);
      await renderOverview(rng.key, createTestClient());
      await screen.findByRole("listitem", { name: child.name });
      fireEvent.click(
        await within(row(child)).findByRole("button", { name: "Expand" }),
      );
      await screen.findByRole("listitem", { name: grandchild.name });
      drag(grandchild);
      await waitFor(() => expect(section().hasAttribute("data-droppable")).toBe(true));
      fireEvent.drop(section(), { dataTransfer: new DataTransfer() });
      await waitFor(() =>
        expect(
          within(row(child)).queryByRole("button", { name: /Expand|Collapse/ }),
        ).toBeNull(),
      );
    });

    describe("on a range with no children", () => {
      const addLine = async (): Promise<HTMLElement> =>
        await screen.findByRole("button", { name: "Child range" });

      /** Renders the overview beside a button that drags the range. */
      const renderWithSource = async (
        rng: ranger.Range,
        dragged: ranger.Range,
        as: Synnax = createTestClient(),
        findLine: () => Promise<HTMLElement> = addLine,
      ): Promise<void> => {
        const Source = (): ReactElement => {
          const { startDrag } = Haul.useDrag({ type: "test-source" });
          return createElement("button", {
            "aria-label": "Drag range",
            onDragStart: (event: DragEvent) =>
              startDrag({
                event,
                items: [Ranger.createHaulItem(dragged.payload)],
                preview: null,
              }),
          });
        };
        const provider = ({ children }: PropsWithChildren): ReactElement =>
          createElement(HaulProvider, null, createElement(Source), children);
        await renderOverview(rng.key, as, { provider });
        await findLine();
        fireEvent.dragStart(screen.getByRole("button", { name: "Drag range" }), {
          dataTransfer: new DataTransfer(),
        });
      };

      it("should make a range dropped on the add line its first child", async () => {
        const rng = await createTestRange(client);
        const dragged = await createTestRange(client);
        await renderWithSource(rng, dragged);
        const line = await addLine();
        await waitFor(() => expect(line.hasAttribute("data-droppable")).toBe(true));
        fireEvent.drop(line, { dataTransfer: new DataTransfer() });
        await waitFor(async () => expect(await readParent(dragged)).toBe(rng.key));
        await screen.findByRole("listitem", { name: dragged.name });
        expect(screen.queryByRole("button", { name: "Child range" })).toBeNull();
      });

      it("should show the add line once the last child leaves", async () => {
        const rng = await createTestRange(client);
        const child = await createChild(rng);
        await renderOverview(rng.key, createTestClient());
        await screen.findByRole("listitem", { name: child.name });
        await client.ranges.setParent(child.key, null);
        await addLine();
        expect(screen.queryByRole("group", { name: "Child ranges" })).toBeNull();
      });

      it("should take a drop from a user who can update but not create ranges", async () => {
        const as = await createTestClientWithGrants(client, {
          update: [ranger.TYPE_RESOURCE_ID],
          retrieve: READS,
        });
        const rng = await createTestRange(client);
        const dragged = await createTestRange(client);
        const emptyLine = async (): Promise<HTMLElement> =>
          await screen.findByText("No child ranges");
        await renderWithSource(rng, dragged, as, emptyLine);
        expect(screen.queryByRole("button", { name: "Child range" })).toBeNull();
        const line = await emptyLine();
        await waitFor(() => expect(line.hasAttribute("data-droppable")).toBe(true));
        fireEvent.drop(line, { dataTransfer: new DataTransfer() });
        await waitFor(async () => expect(await readParent(dragged)).toBe(rng.key));
        await screen.findByRole("listitem", { name: dragged.name });
      });

      it("should refuse a range that the user cannot update", async () => {
        const as = await createTestClientWithGrants(client, {
          create: [ranger.TYPE_RESOURCE_ID],
          retrieve: READS,
        });
        const rng = await createTestRange(client);
        const dragged = await createTestRange(client);
        await renderWithSource(rng, dragged, as);
        // Once the ranges related to the drag load, only the access check refuses it.
        const related = {
          where: {
            or: [{ ancestors: [dragged.key] }, { key: { in: [dragged.key] } }],
          },
        };
        await waitFor(() => expect(as.ranges.watch(related).getCached()).toBeDefined());
        await act(async () => {});
        expect((await addLine()).hasAttribute("data-droppable")).toBe(false);
      });
    });
  });

  describe("tab", () => {
    it("should list the children of the range that the tab swaps to", async () => {
      const parent = await createTestRange(client);
      const other = await createTestRange(client);
      const { setTabResource } = await renderOverview(other.key);
      await screen.findByDisplayValue(other.name);
      // The client marks a parent only from the creates that it streams, so the child
      // comes after the render.
      const child = await createChild(parent);
      await setTabResource(parent.key);
      await screen.findByDisplayValue(parent.name);
      await screen.findByRole("listitem", { name: child.name });
    });

    it("should drop an open draft when the tab swaps to another range", async () => {
      const rng = await createTestRange(client);
      const other = await createTestRange(client);
      const { setTabResource } = await renderOverview(rng.key);
      fireEvent.click(await screen.findByRole("button", { name: "Metadata" }));
      await screen.findByPlaceholderText("Key");
      await setTabResource(other.key);
      await screen.findByDisplayValue(other.name);
      expect(screen.queryByPlaceholderText("Key")).toBeNull();
    });

    it("should show the tombstone in place of the overview once the range is deleted", async () => {
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      await screen.findByDisplayValue(rng.name);
      await act(async () => await client.ranges.delete(rng.key));
      await screen.findByText(`${rng.name} was deleted`);
      expect(screen.queryByDisplayValue(rng.name)).toBeNull();
    });

    it("should show the overview again once the deleted range is restored", async () => {
      const { restore } = TAB;
      assert(restore != null);
      const rng = await createTestRange(client);
      await renderOverview(rng.key);
      await screen.findByDisplayValue(rng.name);
      await act(async () => await client.ranges.delete(rng.key));
      await screen.findByText(`${rng.name} was deleted`);
      await act(async () => await restore({ client, resource: rng.resourceID }));
      await screen.findByDisplayValue(rng.name);
    });

    it("should restore a deleted range under its original key", async () => {
      const { restore } = TAB;
      assert(restore != null);
      const rng = await createTestRange(client);
      // Restore rebuilds from the corpse the cache holds, which exists only once the
      // client has seen the range live.
      await client.ranges.retrieve(rng.key);
      await client.ranges.delete(rng.key);
      await waitFor(() =>
        expect(query.Deleted.matches(client.ranges.watch(rng.key).getCached())).toBe(
          true,
        ),
      );
      await restore({ client, resource: rng.resourceID });
      // Read back through a second client: the restoring client writes through to its
      // own cache, so a retrieve on it would pass even if the Core never got it.
      const remote = createTestClient();
      const [restored] = await remote.ranges.retrieve([rng.key]);
      expect(restored.name).toEqual(rng.name);
      expect(restored.timeRange).toEqual(rng.timeRange);
      // Name lookups read the range through the resource service.
      const named = await remote.resources.retrieve(rng.resourceID);
      expect(named.name).toEqual(rng.name);
    });
  });

  describe("permissions", () => {
    const renderAs = async (grants: Grants): Promise<ranger.Range> => {
      const as = await createTestClientWithGrants(client, {
        ...grants,
        retrieve: READS,
      });
      const rng = await createTestRange(client);
      await renderOverview(rng.key, as);
      return rng;
    };

    it("should show the name as text to a subject who cannot update the range", async () => {
      const rng = await renderAs({});
      // The tab shows the name too.
      expect(await screen.findAllByText(rng.name)).toHaveLength(2);
      expect(screen.queryByDisplayValue(rng.name)).toBeNull();
    });

    it("should show metadata without edit controls to a subject who may not update the range", async () => {
      const rng = await createTestRange(client);
      await rng.metadata.create("operator", "ada");
      const as = await createTestClientWithGrants(client, {
        create: [lineplot.TYPE_RESOURCE_ID],
        retrieve: READS,
      });
      await renderOverview(rng.key, as);
      // Both grants answer from one policy read, so this button shows that it landed.
      await screen.findByRole("button", { name: "Plot" });
      await screen.findByText("ada");
      expect(screen.queryByDisplayValue("ada")).toBeNull();
      expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
      expect(queryIconButton(document.body, "add")).toBeNull();
    });

    it("should show the parent with no way to change it", async () => {
      const top = await createTestRange(client);
      const rng = await createChild(top);
      const as = await createTestClientWithGrants(client, {
        create: [lineplot.TYPE_RESOURCE_ID],
        retrieve: READS,
      });
      await renderOverview(rng.key, as);
      // Both grants answer from one policy read, so this button shows that it landed.
      await screen.findByRole("button", { name: "Plot" });
      await screen.findByRole("button", { name: top.name });
      expect(screen.queryByRole("button", { name: "Set parent" })).toBeNull();
    });

    it("should offer a child range but no plot to a subject who may create only ranges", async () => {
      await renderAs({ create: [ranger.TYPE_RESOURCE_ID] });
      await screen.findByRole("button", { name: "Child range" });
      expect(screen.queryByRole("button", { name: "Plot" })).toBeNull();
    });

    it("should offer a plot but no child range to a subject who may create only line plots", async () => {
      await renderAs({ create: [lineplot.TYPE_RESOURCE_ID] });
      await screen.findByRole("button", { name: "Plot" });
      expect(screen.queryByRole("button", { name: "Child range" })).toBeNull();
      expect(screen.queryByText("No child ranges")).toBeNull();
    });
  });
});
