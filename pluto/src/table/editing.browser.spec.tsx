// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { box, color as xcolor, DataType, type dimensions, id } from "@synnaxlabs/x";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import { type ReactElement, Suspense, useEffect, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Channel } from "@/channel";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const client = createTestClient();

const BINDINGS = {
  [Table.BOLD_COMMAND]: ["Mod+B"],
  [Table.EDIT_TEXT_COMMAND]: ["Enter", "F2"],
  [Table.CLEAR_SELECTION_COMMAND]: ["Escape"],
  [Table.ERASE_COMMAND]: ["Delete"],
  [Table.SELECT_VARIANT_COMMAND]: ["Mod+Alt+A"],
};

const MENU = (
  <>
    <Table.Menu.ClipboardItems />
    <Table.Menu.SelectSameTypeItem />
    <Table.Menu.SelectAllItem />
    <Table.Menu.DeleteItems />
  </>
);

/** Starts a drag of the items, as an item of a list does. */
const Source = ({ items }: Pick<Haul.DraggingState, "items">): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "Spec" });
  return (
    <div
      className="source"
      draggable
      onDragStart={(event) => startDrag({ event, items, preview: "" })}
      onDragEnd={onDragEnd}
    />
  );
};

const get = <E extends Element = Element>(selector: string): E => {
  const el = document.querySelector<E>(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};
const cellOf = (key: string): Element => get(`#${key}`);

interface SetupOptions extends Partial<Table.TableProps> {
  start?: string[];
  /** What a drag of the source holds. */
  items?: Haul.Item[];
  /** The channel of b1. */
  channel?: channel.Key;
  /** Takes the place of the text in a1. */
  a1?: Table.Cell.Config;
  /** Takes the place of the readout in b1. Its channels then hold no value. */
  b1?: Table.Cell.Config;
  /** The value of the channel. Every readout then shows it. */
  reading?: number;
  count?: number;
  /** The size of the tab. A small one shows only a part of the table. */
  view?: dimensions.Dimensions;
}

const READOUT = [Table.Cell.createHaulItem("readout")];

// Rows of a text and a readout, three by default: a1 b1, a2 b2, a3 b3.
const setup = async ({
  start = [],
  items = READOUT,
  channel = 0,
  a1,
  b1,
  reading,
  count = 3,
  view = { width: 600, height: 400 },
  ...props
}: SetupOptions = {}) => {
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "editing",
    rows: Array.from({ length: count }, (_, y) => y + 1).map((row) => ({
      key: `r${row}`,
      size: 40,
      cells: [
        {
          key: `a${row}`,
          config:
            row === 1 && a1 != null ? a1 : { variant: "text", value: `text ${row}` },
        },
        {
          key: `b${row}`,
          config:
            row === 1 && b1 != null
              ? b1
              : {
                  variant: "readout",
                  units: `u${row}`,
                  channel: reading != null || row === 1 ? channel : 0,
                },
        },
      ],
    })),
    columns: [{ size: 100 }, { size: 100 }],
  });
  const values = reading == null ? {} : { [channel]: reading };
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...readout.REGISTRY,
      ...setpoint.REGISTRY,
      ...stateIndicator.REGISTRY,
    },
    // The other cells look their channels up in the Core.
    telemFactories:
      b1 == null && reading == null ? [] : [TelemTest.createChannels(values).factory],
    renderContext: canvasTest.record(),
  });
  const onSelectionChange = vi.fn<(cells: string[]) => void>();
  const onChangeVariant = vi.fn();
  const Editor = (): ReactElement => {
    const [selected, setSelected] = useState(start);
    const [editable, setEditable] = useState(true);
    return (
      <>
        <button className="view" onClick={() => setEditable((prev) => !prev)} />
        <Table.Table
          visible
          editable={editable}
          menu={MENU}
          selected={selected}
          onSelectionChange={(cells) => {
            onSelectionChange(cells);
            setSelected(cells);
          }}
          onChangeVariant={onChangeVariant}
          {...props}
        />
      </>
    );
  };
  const statuses = vi.fn<() => unknown[]>().mockReturnValue([]);
  const Statuses = (): null => {
    const { statuses: shown } = Status.useNotifications();
    useEffect(() => void statuses.mockReturnValue(shown), [shown]);
    return null;
  };
  await renderThemed(
    <Synnax>
      <Statuses />
      <Shortcut.Provider bindings={BINDINGS} os="Windows">
        <Haul.Provider>
          <Suspense>
            <Source items={items} />
            <div style={view}>
              <Table.Suspended tableKey={key}>
                <Editor />
              </Table.Suspended>
            </div>
          </Suspense>
        </Haul.Provider>
      </Shortcut.Provider>
    </Synnax>,
  );
  await expect.poll(() => document.querySelector("#a1")).not.toBeNull();
  const retrieve = async (): Promise<table.Table> =>
    await client.tables.retrieve({ key });
  const stored = async (cell: string): Promise<table.Cell> => {
    const t = await retrieve();
    const found = t.rows.flatMap(({ cells }) => cells).find((c) => c.key === cell);
    assertDefined(found, `${cell} is not in the table`);
    return found;
  };
  return { key, onSelectionChange, onChangeVariant, stored, retrieve, statuses };
};

const startDrag = () =>
  fireEvent.dragStart(get(".source"), { dataTransfer: new DataTransfer() });
const dragOver = (target: Element) => {
  const at = box.center(box.construct(target));
  fireEvent.dragEnter(target);
  fireDragEvent(target, "dragOver", at);
  return at;
};

const openMenu = async (cell: string) =>
  await userEvent.click(cellOf(cell), { button: "right" });
const choose = async (name: string) =>
  await userEvent.click(page.getByRole("menuitem", { name }));

describe("Table editing", () => {
  it("should keep the selection on a click in a dialog that a cell opened", async () => {
    const { key: commandChannel } = await client.channels.create({
      name: id.create(),
      dataType: DataType.UINT8,
      virtual: true,
    });
    const { onSelectionChange } = await setup({
      b1: Table.Cell.configZ.parse({ variant: "switch", commandChannel }),
    });
    const toggleEditing = () => fireEvent.click(get(".view"));
    toggleEditing();
    // With no state from the device, a click asks for the value.
    await userEvent.click(page.getByRole("checkbox"));
    const off = page.getByRole("menuitem", { name: "Off" });
    await expect.element(off).toBeVisible();
    toggleEditing();
    fireEvent.click(off.element());
    expect(onSelectionChange).not.toHaveBeenCalled();
    fireEvent.click(cellOf("b1"));
    expect(onSelectionChange).toHaveBeenLastCalledWith(["b1"]);
  });

  describe("clipboard from the menu", () => {
    it("should copy a cell and paste it over another", async () => {
      const { stored } = await setup();
      await openMenu("a1");
      await choose("Copy");
      await openMenu("a3");
      await choose("Paste");
      await expect
        .poll(async () => (await stored("a3")).config)
        .toMatchObject({ value: "text 1" });
      expect((await stored("a1")).config).toMatchObject({ value: "text 1" });
    });

    it("should erase the cells that it cuts", async () => {
      const { stored } = await setup();
      await openMenu("a1");
      await choose("Cut");
      await expect
        .poll(async () => (await stored("a1")).config)
        .toMatchObject({ variant: "text", value: "" });
      await openMenu("a2");
      await choose("Paste");
      await expect
        .poll(async () => (await stored("a2")).config)
        .toMatchObject({ value: "text 1" });
    });
  });

  describe("menu", () => {
    it("should open nothing without a menu", async () => {
      await setup({ menu: undefined });
      await openMenu("a1");
      expect(document.querySelector('[role="menu"]')).toBeNull();
    });

    it("should act on the selection only over the table", async () => {
      await setup({ start: ["a1"] });
      await openMenu("a1");
      await expect.element(page.getByText("Delete row 1")).toBeVisible();
      await userEvent.keyboard("{Escape}");
      const position = { x: 500, y: 350 };
      const blank = get(".pluto-table-surface__scroll");
      await userEvent.click(blank, { button: "right", position });
      await expect.element(page.getByText("Select all")).toBeVisible();
      expect(document.body.textContent).not.toContain("Delete row 1");
    });

    it("should act on the row whose number it opens on", async () => {
      const { onSelectionChange } = await setup({ start: ["a1"] });
      await openMenu("resizer-y-r2");
      await expect.element(page.getByText("Delete row 2")).toBeVisible();
      expect(document.body.textContent).not.toContain("Delete column");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a2", "b2"]);
    });

    it("should select every cell of the types in the selection", async () => {
      const { onSelectionChange } = await setup();
      await openMenu("b2");
      await choose("Select same type");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b1", "b2", "b3"]);
    });

    it("should leave the keys at the place of a row that it deletes", async () => {
      const { onSelectionChange } = await setup();
      await openMenu("b1");
      await choose("Delete row 1");
      await userEvent.keyboard("{ArrowDown}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b2"]);
      await userEvent.keyboard("{ArrowDown}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b3"]);
    });
  });

  describe("keys", () => {
    const { textStyle } = Table.Cell.defaultConfig("text");
    const label = textStyle.type === "named" ? textStyle.key : null;

    // The weight of each text, or the key of its style.
    const weights = async (stored: (cell: string) => Promise<table.Cell>) =>
      await Promise.all(
        ["a1", "a2"].map(async (key) => {
          const { config } = await stored(key);
          if (config.variant !== "text") return null;
          const { textStyle } = config;
          return textStyle.type === "fixed" ? textStyle.weight : textStyle.key;
        }),
      );

    it("should make text bold, and regular once all of it is bold", async () => {
      const { stored } = await setup();
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, label]);
      fireEvent.click(cellOf("a2"), { shiftKey: true });
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, 600]);
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([400, 400]);
    });

    it("should keep the size and the color of the style when text becomes bold", async () => {
      const color = { type: "fixed", value: xcolor.construct("#ff0000") } as const;
      const style = await client.textStyles.create({
        name: uniqueName("style"),
        size: 23,
        weight: 400,
        color,
      });
      const { stored } = await setup({
        a1: {
          ...Table.Cell.defaultConfig("text"),
          value: "Tank",
          textStyle: { type: "named", key: style.key },
        },
      });
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect
        .poll(async () => (await stored("a1")).config)
        .toEqual({
          variant: "text",
          value: "Tank",
          textStyle: { type: "fixed", size: 23, weight: 600 },
          textColor: color,
        });
    });

    const textOf = async (
      stored: (cell: string) => Promise<table.Cell>,
      cell: string,
    ): Promise<string | null> => {
      const { config } = await stored(cell);
      return config.variant === "text" ? config.value : null;
    };
    const editing = (): Element | null =>
      document.querySelector('.pluto-table [contenteditable="true"]');

    it.each(["Enter", "F2"])("should edit the selected text on %s", async (key) => {
      const { stored, onSelectionChange } = await setup();
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard(`{${key}}`);
      await expect.poll(editing).not.toBeNull();
      expect(cellOf("a1").contains(editing())).toBe(true);
      await userEvent.keyboard("new{Enter}");
      await expect.poll(async () => await textOf(stored, "a1")).toBe("new");
      expect(editing()).toBeNull();
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a2"]);
      await userEvent.keyboard("{Enter}");
      await expect.poll(editing).not.toBeNull();
      await userEvent.keyboard("next{Shift>}{Enter}{/Shift}");
      await expect.poll(async () => await textOf(stored, "a2")).toBe("next");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a1"]);
    });

    it("should go down from the text under edit, one cell with any modifier", async () => {
      const { onSelectionChange } = await setup();
      await clickInPage(cellOf("a1"));
      // The last cell that a click acted on is not the selected one.
      fireEvent.click(cellOf("a3"), { ctrlKey: true });
      fireEvent.click(cellOf("a3"), { ctrlKey: true });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a1"]);
      await userEvent.keyboard("{Enter}");
      await expect.poll(editing).not.toBeNull();
      await userEvent.keyboard("{Control>}{Enter}{/Control}");
      expect(editing()).toBeNull();
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a2"]);
    });

    it.each([{ isComposing: true }, { keyCode: 229 }])(
      "should leave an Enter to the input method that takes it (%o)",
      async (init) => {
        const { onSelectionChange } = await setup();
        await clickInPage(cellOf("a1"));
        await userEvent.keyboard("{Enter}");
        await expect.poll(editing).not.toBeNull();
        onSelectionChange.mockClear();
        fireEvent.keyDown(editing() as Element, { key: "Enter", ...init });
        expect(editing()).not.toBeNull();
        expect(onSelectionChange).not.toHaveBeenCalled();
      },
    );

    it("should edit only a lone text cell", async () => {
      await setup();
      await clickInPage(cellOf("b1"));
      await userEvent.keyboard("{Enter}");
      fireEvent.click(cellOf("a1"));
      fireEvent.click(cellOf("a2"), { shiftKey: true });
      await userEvent.keyboard("{Enter}");
      await expectAlways(() => expect(editing()).toBeNull());
    });

    it("should edit the one cell that is left when Delete removes the others", async () => {
      await setup({ start: ["a1"] });
      fireEvent.click(get("#resizer-y-r2"), { ctrlKey: true });
      await userEvent.keyboard("{Delete}");
      await expect.poll(() => document.querySelector("#a2")).toBeNull();
      await userEvent.keyboard("{F2}");
      await expect.poll(editing).not.toBeNull();
      expect(cellOf("a1").contains(editing())).toBe(true);
    });

    it("should clear the selection on Escape, but not from a text under edit", async () => {
      const { stored, onSelectionChange } = await setup();
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard("{Enter}");
      await expect.poll(editing).not.toBeNull();
      onSelectionChange.mockClear();
      await userEvent.keyboard("new{Escape}");
      await expect.poll(editing).toBeNull();
      expect(await textOf(stored, "a1")).toBe("text 1");
      expect(onSelectionChange).not.toHaveBeenCalled();
      await userEvent.keyboard("{Escape}");
      expect(onSelectionChange).toHaveBeenLastCalledWith([]);
    });

    it.each(["Control", "Meta"])(
      "should go to the edge of the table with %s and an arrow key",
      async (mod) => {
        const { onSelectionChange } = await setup();
        await clickInPage(cellOf("a1"));
        await userEvent.keyboard(`{${mod}>}{ArrowDown}{/${mod}}`);
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a3"]);
        await userEvent.keyboard(`{${mod}>}{Shift>}{ArrowUp}{/Shift}{/${mod}}`);
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a1", "a2", "a3"]);
      },
    );

    it("should leave a readout as it is", async () => {
      const { stored } = await setup();
      const before = await stored("b1");
      await clickInPage(cellOf("b1"));
      await userEvent.keyboard("{Control>}b{/Control}");
      fireEvent.click(cellOf("a1"), { shiftKey: true });
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, label]);
      expect(await stored("b1")).toEqual(before);
    });
  });

  it("should copy the values of selected readouts out of view", async () => {
    const { key: channel } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    // The view shows about nine rows.
    const count = 20;
    const copied = Array.from({ length: count }, (_, y) => y + 1);
    const start = copied.flatMap((row) => [`a${row}`, `b${row}`]);
    await setup({ channel, reading: 12.5, count, start });
    const copy = (): string[] => {
      const clipboardData = new DataTransfer();
      const init = { clipboardData, bubbles: true, cancelable: true };
      cellOf("a1").dispatchEvent(new ClipboardEvent("copy", init));
      return clipboardData.getData("text/plain").split("\n");
    };
    const lines = copied.map((row) => `text ${row}\t12.50`);
    await expect.poll(copy, { timeout: 5000 }).toEqual(lines);
  });

  describe("in a view smaller than the table", () => {
    afterEach(() => void vi.restoreAllMocks());

    const view = { width: 180, height: 100 };
    const scroller = (): Element => get(".pluto-table-surface__scroll");
    // The space inside the scrollbars, which cover what is past it.
    const shown = (): box.Box => {
      const { clientWidth: width, clientHeight: height } = scroller();
      return box.construct(box.topLeft(box.construct(scroller())), { width, height });
    };
    const isInView = (cell: string): boolean =>
      box.contains(shown(), box.construct(cellOf(cell)));

    it("should scroll to the cell that a key selects, and back to the start", async () => {
      await setup({ view });
      // A headless browser draws no scrollbars. A border takes the same space.
      const { style } = get<HTMLElement>(".pluto-table-surface__scroll");
      style.borderRight = style.borderBottom = "6px solid transparent";
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard("{ArrowDown}{ArrowDown}{ArrowRight}");
      await expect.poll(() => isInView("b3")).toBe(true);
      await userEvent.keyboard("{Control>}{ArrowUp}{ArrowLeft}{/Control}");
      await expect.poll(() => isInView("a1")).toBe(true);
      expect(scroller().scrollTop).toBe(0);
      expect(scroller().scrollLeft).toBe(0);
    });

    it.each([
      ["a drag over cells", () => cellOf("a1"), ["a1", "a2", "a3"]],
      ["the fill handle", () => get(".pluto-table-frame__fill-handle"), null],
      ["a row on the move", () => get("#resizer-y-r1 .pluto-table__label"), null],
    ])("should scroll while %s waits at the edge", async (_, target, selected) => {
      const { onSelectionChange } = await setup({ view, start: ["a1"] });
      const el = target();
      const { x, y } = box.center(box.construct(el));
      const { bottom } = scroller().getBoundingClientRect();
      const pointer = { pointerId: 1, isPrimary: true, button: 0, clientX: x };
      fireEvent.pointerDown(el, { ...pointer, clientY: y });
      fireEvent.pointerMove(window, { ...pointer, clientY: y + 10 });
      fireEvent.pointerMove(window, { ...pointer, clientY: bottom - 4 });
      const { scrollHeight, clientHeight } = scroller();
      await expect
        .poll(() => scroller().scrollTop)
        .toBeGreaterThanOrEqual(scrollHeight - clientHeight - 1);
      if (selected != null)
        expect(onSelectionChange).toHaveBeenLastCalledWith(selected);
      fireEvent.pointerUp(window, { ...pointer, clientY: bottom - 4 });
      scroller().scrollTop = 0;
      await expectAlways(() => expect(scroller().scrollTop).toBe(0));
    });

    it("should scroll by less than a pixel a frame when just past the edge", async () => {
      await setup({ view });
      const el = cellOf("a1");
      const { x, y } = box.center(box.construct(el));
      const { bottom } = scroller().getBoundingClientRect();
      const pointer = { pointerId: 1, isPrimary: true, button: 0, clientX: x };
      fireEvent.pointerDown(el, { ...pointer, clientY: y });
      fireEvent.pointerMove(window, { ...pointer, clientY: y + 10 });
      fireEvent.pointerMove(window, { ...pointer, clientY: bottom - 22 });
      await expect.poll(() => scroller().scrollTop).toBeGreaterThan(5);
      fireEvent.pointerUp(window, { ...pointer, clientY: bottom - 22 });
    });

    it("should not scroll the wrong way when the first frame began before it", async () => {
      await setup({ view });
      scroller().scrollTop = 10;
      const tops: number[] = [];
      const request = window.requestAnimationFrame.bind(window);
      // A busy page draws a frame late, with the time when the frame began.
      vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) =>
        request((now) => {
          callback(now - 100);
          tops.push(scroller().scrollTop);
        }),
      );
      const el = cellOf("a1");
      const { x, y } = box.center(box.construct(el));
      const { bottom } = scroller().getBoundingClientRect();
      const pointer = { pointerId: 1, isPrimary: true, button: 0, clientX: x };
      fireEvent.pointerDown(el, { ...pointer, clientY: y });
      fireEvent.pointerMove(window, { ...pointer, clientY: bottom - 4 });
      await expect.poll(() => scroller().scrollTop).toBeGreaterThan(15);
      expect(Math.min(...tops)).toBeGreaterThanOrEqual(10);
      fireEvent.pointerUp(window, { ...pointer, clientY: bottom - 4 });
    });

    it("should scroll every way, and stop on Escape", async () => {
      await setup({ view });
      const el = cellOf("a1");
      const { x, y } = box.center(box.construct(el));
      const { left, right, top, bottom } = scroller().getBoundingClientRect();
      const at = (clientX: number, clientY: number) => ({
        pointerId: 1,
        isPrimary: true,
        button: 0,
        clientX,
        clientY,
      });
      const position = () => [scroller().scrollLeft, scroller().scrollTop];
      fireEvent.pointerDown(el, at(x, y));
      fireEvent.pointerMove(window, at(right - 4, bottom - 4));
      await expect.poll(() => isInView("b3")).toBe(true);
      fireEvent.pointerMove(window, at(left + 4, top + 4));
      await expect.poll(position).toEqual([0, 0]);
      fireEvent.pointerMove(window, at(right - 4, bottom - 4));
      await expect.poll(() => isInView("b3")).toBe(true);
      await userEvent.keyboard("{Escape}");
      scroller().scrollTo(0, 0);
      await expectAlways(() => expect(position()).toEqual([0, 0]));
    });
  });

  describe("a drag over cells", () => {
    it("should end on Escape and keep the cells that it selected", async () => {
      const { onSelectionChange } = await setup();
      const at = (cell: string) => {
        const { x, y } = box.center(box.construct(cellOf(cell)));
        return { pointerId: 1, isPrimary: true, button: 0, clientX: x, clientY: y };
      };
      fireEvent.pointerDown(cellOf("a1"), at("a1"));
      fireEvent.pointerMove(window, at("a2"));
      await expect.poll(() => onSelectionChange.mock.lastCall).toEqual([["a1", "a2"]]);
      await userEvent.keyboard("{Escape}");
      fireEvent.pointerMove(window, at("b3"));
      fireEvent.pointerUp(window, at("b3"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a1", "a2"]);
    });
  });

  describe("a drag of a cell type", () => {
    const overlay = (): Element | null => document.querySelector(".pluto-table-drop");
    const targets = (): Element[] => [
      ...document.querySelectorAll(".pluto-table-drop__target"),
    ];
    const over = (cell: string) => dragOver(cellOf(cell));

    it("should light the cells while it can land, and the one under it more", async () => {
      await setup();
      expect(overlay()).toBeNull();
      startDrag();
      await expect.poll(overlay).not.toBeNull();
      expect(targets()).toHaveLength(0);
      const light = get(".pluto-table-drop");
      expect(computed(light, "background-color")).toBe(
        resolve("var(--haul-background)"),
      );
      const [topLeft, bottomRight] = [
        "border-top-left-radius",
        "border-bottom-right-radius",
      ];
      expect(computed(light, topLeft)).toBe(computed(cellOf("a1"), topLeft));
      expect(computed(light, bottomRight)).toBe(computed(cellOf("b3"), bottomRight));
      over("b2");
      await expect.poll(targets).toHaveLength(1);
      const [target] = targets();
      expect(box.construct(target)).toEqual(box.construct(cellOf("b2")));
      expect(computed(target, "background-color")).toBe(
        resolve("var(--haul-over-background)"),
      );
    });

    it("should light a selected block as one box", async () => {
      await setup({ start: ["a1", "b1", "a2", "b2"] });
      startDrag();
      over("b2");
      await expect.poll(targets).toHaveLength(1);
      const { left, top } = cellOf("a1").getBoundingClientRect();
      const { right, bottom } = cellOf("b2").getBoundingClientRect();
      expect(targets()[0].getBoundingClientRect()).toMatchObject({
        left,
        top,
        right,
        bottom,
      });
    });

    it("should light each cell of a selection with gaps", async () => {
      await setup({ start: ["a1", "b3"] });
      startDrag();
      over("a1");
      await expect.poll(targets).toHaveLength(2);
    });

    it("should change the cell that it lands on and select it", async () => {
      const { onChangeVariant, onSelectionChange } = await setup({ start: ["a1"] });
      startDrag();
      fireDragEvent(cellOf("a3"), "drop", over("a3"));
      expect(onChangeVariant).toHaveBeenCalledExactlyOnceWith(["a3"], "readout");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a3"]);
      expect(document.activeElement).toBe(get(".pluto-table"));
      await expect.poll(overlay).toBeNull();
    });

    it("should change the whole selection when it lands on a part of it", async () => {
      const selected = ["a1", "a2"];
      const { onChangeVariant } = await setup({ start: selected });
      startDrag();
      fireDragEvent(cellOf("a2"), "drop", over("a2"));
      expect(onChangeVariant).toHaveBeenCalledExactlyOnceWith(selected, "readout");
    });

    it.each([
      ["in view mode", { editable: false }],
      ["without a handler", { onChangeVariant: undefined }],
    ])("should not land %s", async (_, props) => {
      const { onChangeVariant } = await setup(props);
      startDrag();
      fireDragEvent(cellOf("a2"), "drop", over("a2"));
      expect(overlay()).toBeNull();
      expect(onChangeVariant).not.toHaveBeenCalled();
    });
  });

  describe("the fill handle", () => {
    const HANDLE = ".pluto-table-frame__fill-handle";
    const createChannels = async (...numbers: number[]) => {
      // A name counts up each of its numbers, so the ID keeps only its letters.
      const base = `fill_${id.create().replaceAll(/\d/g, "")}`;
      return await client.channels.create(
        numbers.map((n) => ({
          name: `${base}_${n}`,
          dataType: DataType.FLOAT32,
          virtual: true,
        })),
      );
    };
    const previews = (): HTMLElement[] => [
      ...document.querySelectorAll<HTMLElement>(".pluto-table-preview__cell"),
    ];
    const texts = () => previews().map(({ textContent }) => textContent);
    const pointer = (type: "Down" | "Move" | "Up", target: Element, y: number) => {
      const { x } = box.center(box.construct(get(HANDLE)));
      fireEvent[`pointer${type}`](target, {
        pointerId: 1,
        isPrimary: true,
        button: 0,
        clientX: x,
        clientY: y,
      });
    };
    // Presses the handle and moves it to the middle of the row count below its block.
    const dragBy = (count: number): number => {
      const { y } = box.center(box.construct(get(HANDLE)));
      const to = y + (count - 0.5) * 40;
      pointer("Down", get(HANDLE), y);
      pointer("Move", document.body, y + 10);
      pointer("Move", document.body, to);
      return to;
    };

    it("should sit on the corner of a selected block", async () => {
      await setup({ start: ["a1", "b1", "a2", "b2"] });
      const { x, y } = box.center(box.construct(get(HANDLE)));
      const { right, bottom } = cellOf("b2").getBoundingClientRect();
      // A cell reaches one pixel over the line that it shares with the next.
      expect(Math.abs(x - right)).toBeLessThanOrEqual(1);
      expect(Math.abs(y - bottom)).toBeLessThanOrEqual(1);
      expect(document.elementFromPoint(right + 4, bottom + 4)).toBe(get(HANDLE));
    });

    it.each([
      ["with a selection that is no block", { start: ["a1", "b2"] }],
      ["in view mode", { start: ["a1"], editable: false }],
      ["with no selection", {}],
    ])("should not show %s", async (_, options) => {
      await setup(options);
      expect(document.querySelector(HANDLE)).toBeNull();
    });

    it("should draw what each cell gets, and fill the cells on release", async () => {
      const [first, second, third] = await createChannels(1, 2, 3);
      const { onSelectionChange, retrieve } = await setup({
        start: ["a1", "b1"],
        channel: first.key,
      });
      const to = dragBy(2);
      await expect.poll(texts).toEqual(["text 2", "text 3", second.name, third.name]);
      expect(box.construct(previews()[2])).toEqual(box.construct(cellOf("b2")));
      pointer("Up", document.body, to);
      await expect
        .poll(async () => (await retrieve()).rows.map(({ cells }) => cells[1].config))
        .toMatchObject([
          { units: "u1", channel: first.key },
          { units: "u1", channel: second.key },
          { units: "u1", channel: third.key },
        ]);
      await expect.poll(previews).toHaveLength(0);
      expect(onSelectionChange).toHaveBeenLastCalledWith([
        "a1",
        "b1",
        "a2",
        "a3",
        "b2",
        "b3",
      ]);
    });

    it("should hide itself and the add controls while the preview shows", async () => {
      await setup({ start: ["a1"] });
      const visibility = () =>
        [HANDLE, ".pluto-table-frame__add-row", ".pluto-table-frame__add-col"].map(
          (selector) => computed(get(selector), "visibility"),
        );
      expect(visibility()).toEqual(["visible", "visible", "visible"]);
      const to = dragBy(1);
      await expect.poll(visibility).toEqual(["hidden", "hidden", "hidden"]);
      pointer("Up", document.body, to);
      await expect.poll(visibility).toEqual(["visible", "visible", "visible"]);
    });

    it("should warn about a channel that it does not find", async () => {
      const [first, second] = await createChannels(1, 2);
      const { retrieve, statuses } = await setup({ start: ["b1"], channel: first.key });
      const to = dragBy(2);
      await expect.poll(texts).toEqual([second.name, "No channel"]);
      pointer("Up", document.body, to);
      await expect
        .poll(async () => (await retrieve()).rows.map(({ cells }) => cells[1].config))
        .toMatchObject([
          { channel: first.key },
          { channel: second.key },
          { channel: 0 },
        ]);
      const missing = `${first.handle.slice(0, -1)}3`;
      await expect.poll(statuses).toMatchObject([
        {
          variant: "warning",
          message: "1 channel not set",
          description: `There is no single match for \`${missing}\`. Set the channels of these cells by hand.`,
        },
      ]);
    });

    it("should add rows past the end of the table", async () => {
      const { retrieve } = await setup({ start: ["a2", "a3"] });
      const to = dragBy(2);
      await expect.poll(texts).toEqual(["text 4", "text 5"]);
      pointer("Up", document.body, to);
      await expect
        .poll(async () => (await retrieve()).rows.map(({ cells }) => cells[0].config))
        .toMatchObject([1, 2, 3, 4, 5].map((n) => ({ value: `text ${n}` })));
    });

    it("should fill nothing when editing turns off during the drag", async () => {
      const { onSelectionChange, retrieve } = await setup({ start: ["a1"] });
      const before = await retrieve();
      const to = dragBy(2);
      await expect.poll(previews).toHaveLength(2);
      await clickInPage(get(".view"));
      expect(previews()).toHaveLength(0);
      fireEvent.pointerUp(document.body, { pointerId: 1, clientY: to });
      await new Promise((resolve) => setTimeout(resolve, 100));
      expect(await retrieve()).toEqual(before);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should fill from the table as it was at the release", async () => {
      const [first, second, , , fifth] = await createChannels(1, 2, 3, 4, 5);
      const { key, stored } = await setup({ start: ["b1"], channel: first.key });
      const to = dragBy(1);
      await expect.poll(texts).toEqual([second.name]);
      const { config } = await stored("b1");
      const retrieve = client.channels.retrieve.bind(client.channels);
      // Another person changes the source while the fill looks up its channels.
      const spy = vi
        .spyOn(client.channels, "retrieve")
        .mockImplementationOnce(async () => {
          const changed = { ...config, channel: fifth.key } as Table.Cell.Config;
          await client.tables.dispatch(key, [
            table.setCell({ cell: { key: "b1", config: changed } }),
          ]);
          return await retrieve([first.key]);
        });
      pointer("Up", document.body, to);
      await expect
        .poll(async () => (await stored("b2")).config)
        .toMatchObject({ units: "u1", channel: second.key });
      spy.mockRestore();
    });

    describe("while the fill looks up its channels", () => {
      // Releases a drag over one cell, and holds its first lookup until land is called.
      const release = async () => {
        const [first, second] = await createChannels(1, 2);
        const rendered = await setup({ start: ["b1"], channel: first.key });
        const to = dragBy(1);
        await expect.poll(texts).toEqual([second.name]);
        const retrieve = client.channels.retrieve.bind(client.channels);
        const { promise: held, resolve: land } = Promise.withResolvers<void>();
        const spy = vi
          .spyOn(client.channels, "retrieve")
          .mockImplementationOnce(async () => {
            await held;
            return await retrieve([first.key]);
          });
        pointer("Up", document.body, to);
        await expect.poll(() => spy.mock.calls.length).toBeGreaterThan(0);
        const channelOf = async () => (await rendered.stored("b2")).config;
        return { ...rendered, second, land, channelOf };
      };

      afterEach(() => void vi.restoreAllMocks());

      it("should keep the preview and let no other drag start", async () => {
        const { second, land, channelOf } = await release();
        expect(texts()).toEqual([second.name]);
        expect(document.querySelector(HANDLE)).toBeNull();
        land();
        await expect.poll(channelOf).toMatchObject({ channel: second.key });
        await expect.poll(previews).toHaveLength(0);
        expect(document.querySelector(HANDLE)).not.toBeNull();
      });

      it("should fill nothing after Escape", async () => {
        const { land, channelOf, onSelectionChange } = await release();
        await userEvent.keyboard("{Escape}");
        expect(previews()).toHaveLength(0);
        expect(document.querySelector(HANDLE)).not.toBeNull();
        land();
        await new Promise((resolve) => setTimeout(resolve, 100));
        expect(await channelOf()).toMatchObject({ channel: 0 });
        expect(onSelectionChange).not.toHaveBeenCalled();
      });

      it("should keep a selection that a person makes", async () => {
        const { second, land, channelOf, onSelectionChange } = await release();
        await userEvent.click(cellOf("a3"));
        expect(previews()).toHaveLength(0);
        land();
        await expect.poll(channelOf).toMatchObject({ channel: second.key });
        await expect.poll(() => document.querySelector(HANDLE)).not.toBeNull();
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a3"]);
      });
    });

    it("should keep the focus of the table and select no text", async () => {
      const { onSelectionChange } = await setup({ start: ["a1"] });
      await userEvent.click(cellOf("a1"));
      const el = get(".pluto-table");
      expect(document.activeElement).toBe(el);
      let dragged = "";
      const read = () => (dragged = window.getSelection()?.toString() ?? "");
      window.addEventListener("pointerup", read, { once: true, capture: true });
      await userEvent.dragAndDrop(
        page.elementLocator(get(HANDLE)),
        page.elementLocator(cellOf("b3")),
      );
      await expect
        .poll(() => onSelectionChange.mock.lastCall)
        .toEqual([["a1", "a2", "a3"]]);
      expect(dragged).toBe("");
      expect(document.activeElement).toBe(el);
      await userEvent.click(page.elementLocator(get(HANDLE)));
      expect(document.activeElement).toBe(el);
      expect(computed(get(HANDLE), "touch-action")).toBe("none");
    });

    it("should leave the table and the selection when Escape cancels it", async () => {
      const { onSelectionChange, retrieve } = await setup({ start: ["a1"] });
      const before = await retrieve();
      const to = dragBy(2);
      await expect.poll(previews).toHaveLength(2);
      await userEvent.keyboard("{Escape}");
      expect(previews()).toHaveLength(0);
      pointer("Move", document.body, to + 10);
      pointer("Up", document.body, to);
      expect(previews()).toHaveLength(0);
      expect(await retrieve()).toEqual(before);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });

  describe("a drag of channels", () => {
    const createChannels = async (...suffixes: string[]) => {
      const base = `drop_${id.create()}`;
      const channels = await client.channels.create(
        suffixes.map((suffix) => ({
          name: `${base}${suffix}`,
          dataType: DataType.UINT8,
          virtual: true,
        })),
      );
      return {
        channels,
        items: channels.map(({ key }) => Channel.createHaulItem(key)),
      };
    };
    const allow = () => vi.fn<Table.ConfirmLosses>().mockResolvedValue(true);
    const previews = (): HTMLElement[] => [
      ...document.querySelectorAll<HTMLElement>(".pluto-table-preview__cell"),
    ];
    const blank = (): Element => get(".pluto-table-surface__scroll");

    it("should draw each cell that a drop fills, new rows included", async () => {
      const { channels, items } = await createChannels("_a", "_b");
      await setup({ items, confirmLosses: allow() });
      startDrag();
      dragOver(cellOf("b3"));
      await expect.poll(previews).toHaveLength(3);
      const [first, second, name] = previews();
      expect(box.construct(first)).toEqual(box.construct(cellOf("b3")));
      expect(first.textContent).toBe(channels[0].name);
      // The new row has nothing in it, so its first column takes the name.
      expect(second.textContent).toBe("Readout");
      expect(name.textContent).toBe(channels[1].name);
      const { bottom } = cellOf("b3").getBoundingClientRect();
      expect(name.getBoundingClientRect().top).toBeCloseTo(bottom);
      expect(second.getBoundingClientRect().left).toBeCloseTo(
        name.getBoundingClientRect().right,
      );
    });

    it("should keep a name that is too long for its cell inside it", async () => {
      const { items, channels } = await createChannels("_a_name_wider_than_its_cell");
      await setup({ items, confirmLosses: allow() });
      startDrag();
      dragOver(cellOf("b2"));
      await expect.poll(previews).toHaveLength(1);
      const [preview] = previews();
      expect(preview.textContent).toBe(channels[0].name);
      const text = preview.querySelector(".lyra-text");
      assertDefined(text);
      expect(text.scrollWidth).toBeGreaterThan(text.clientWidth);
      const [inner, outer] = [text, preview].map((el) => el.getBoundingClientRect());
      expect(inner.left).toBeGreaterThanOrEqual(outer.left);
      expect(inner.right).toBeLessThanOrEqual(outer.right);
    });

    it("should cover the readouts that the canvas draws", async () => {
      const { items } = await createChannels("_a");
      await setup({ items, confirmLosses: allow() });
      startDrag();
      dragOver(cellOf("b2"));
      await expect.poll(previews).toHaveLength(1);
      // The frame is a layer of its own, below the canvas.
      const preview = get(".pluto-table-preview");
      expect(preview.closest(".pluto-table-frame")).toBeNull();
      const { container } = await renderThemed(
        <div className="pluto-canvas-container">
          <canvas className="pluto-canvas pluto-canvas--upper2d" />
        </div>,
      );
      const canvas = container.querySelector("canvas");
      assertDefined(canvas);
      expect(computed(canvas, "position")).toBe("absolute");
      expect(Number(computed(preview, "z-index"))).toBeGreaterThan(
        Number(computed(canvas, "z-index")),
      );
      expect(box.construct(previews()[0])).toEqual(box.construct(cellOf("b2")));
    });

    it("should fill the cells that it drew and select them", async () => {
      const { channels, items } = await createChannels("_a", "_b");
      const { onSelectionChange, retrieve } = await setup({
        items,
        confirmLosses: allow(),
      });
      startDrag();
      fireDragEvent(cellOf("b2"), "drop", dragOver(cellOf("b2")));
      await expect
        .poll(async () => (await retrieve()).rows.map(({ cells }) => cells[1].config))
        .toMatchObject([
          { units: "u1", channel: 0 },
          { units: "u2", channel: channels[0].key },
          { units: "u3", channel: channels[1].key },
        ]);
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b2", "b3"]);
      expect(previews()).toHaveLength(0);
    });

    it("should fill a merged cell and select all of it", async () => {
      const { channels, items } = await createChannels("_a");
      const { onSelectionChange, retrieve } = await setup({
        items,
        confirmLosses: allow(),
      });
      const t = await retrieve();
      const row = ["a2", "b2"];
      await client.tables.dispatch(t.key, Table.Merge.merge(t, row));
      const widthOf = (el: Element) => box.width(box.construct(el));
      const width = widthOf(cellOf("a2")) + widthOf(cellOf("b2"));
      await expect
        .poll(() => widthOf(get("#a2 > .pluto-table__cell--content")))
        .toBeCloseTo(width, 0);
      startDrag();
      fireDragEvent(cellOf("a2"), "drop", dragOver(cellOf("a2")));
      await expect
        .poll(async () => (await retrieve()).rows[1].cells[0].config)
        .toMatchObject({ variant: "readout", channel: channels[0].key });
      expect(onSelectionChange).toHaveBeenLastCalledWith(row);
      expect(Table.Merge.mergesOf(await retrieve()).get("a2")?.cells).toEqual(row);
    });

    it("should add a row below the table, with the name of the channel", async () => {
      const { channels, items } = await createChannels("_a");
      const { onSelectionChange, retrieve } = await setup({
        items,
        confirmLosses: allow(),
      });
      startDrag();
      const at = dragOver(blank());
      await expect.poll(previews).toHaveLength(2);
      fireDragEvent(blank(), "drop", at);
      await expect.poll(async () => (await retrieve()).rows.length).toBe(4);
      const { cells } = (await retrieve()).rows[3];
      expect(cells.map(({ config }) => config)).toMatchObject([
        { variant: "text", value: channels[0].name },
        { variant: "readout", channel: channels[0].key, units: "" },
      ]);
      const [name, readout] = cells.map(({ key }) => key);
      expect(onSelectionChange).toHaveBeenLastCalledWith([readout, name]);
    });

    it("should leave the keys at the end when Delete removes a dropped row", async () => {
      const { items } = await createChannels("_a");
      const { onSelectionChange } = await setup({ items, confirmLosses: allow() });
      const numbers = () => document.querySelectorAll('[id^="resizer-y-"]').length;
      const before = numbers();
      startDrag();
      fireDragEvent(blank(), "drop", dragOver(blank()));
      await expect.poll(numbers).toBe(before + 1);
      await userEvent.keyboard("{Delete}");
      await expect.poll(numbers).toBe(before);
      await userEvent.keyboard("{ArrowDown}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a3"]);
    });

    it("should show a name in one line in the column that it widens", async () => {
      // The widest letters, so a width that counts letters is too small. The ID is
      // short, as a column widens to 280 px at most and an ID can hold wide letters.
      const { key: channel, name } = await client.channels.create({
        name: `${id.create().slice(0, 5)}_${"W".repeat(12)}`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      const { retrieve } = await setup({
        items: [Channel.createHaulItem(channel)],
        confirmLosses: allow(),
      });
      startDrag();
      fireDragEvent(blank(), "drop", dragOver(blank()));
      await expect.poll(async () => (await retrieve()).rows.length).toBe(4);
      const [{ key }] = (await retrieve()).rows[3].cells;
      await expect.poll(() => document.querySelector(`#${key}`)).not.toBeNull();
      const text = cellOf(key).querySelector(".lyra-text");
      assertDefined(text);
      expect(text.textContent).toBe(name);
      const lines = document.createRange();
      lines.selectNodeContents(text);
      expect(lines.getClientRects()).toHaveLength(1);
      expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth);
    });

    it("should tell what a drop removes, and keep the table without a yes", async () => {
      const { items } = await createChannels("_a");
      const confirmLosses = vi
        .fn<Table.ConfirmLosses>()
        .mockImplementation(async (read) => {
          expect(read()).toMatchObject([{ x: 0, y: 1, lost: ["text"] }]);
          return await Promise.resolve(false);
        });
      const { key, onSelectionChange, retrieve } = await setup({
        items,
        confirmLosses,
      });
      const before = await client.tables.retrieve({ key });
      startDrag();
      fireDragEvent(cellOf("a2"), "drop", dragOver(cellOf("a2")));
      await expect.poll(() => confirmLosses).toHaveResolvedWith(false);
      expect(await retrieve()).toEqual(before);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it.each([
      ["in view mode", { editable: false }],
      ["with nothing to ask first", { confirmLosses: undefined }],
    ])("should not land %s", async (_, props) => {
      const { items } = await createChannels("_a");
      const confirmLosses = allow();
      await setup({ items, confirmLosses, ...props });
      startDrag();
      fireDragEvent(cellOf("b2"), "drop", dragOver(cellOf("b2")));
      expect(previews()).toHaveLength(0);
      expect(document.querySelector(".pluto-table-drop")).toBeNull();
      expect(confirmLosses).not.toHaveBeenCalled();
    });
  });

  describe("add count", () => {
    const LIMIT = [
      ["col", "Add 100 columns or fewer at a time"],
      ["row", "Add 100 rows or fewer at a time"],
    ] as const;
    const control = (kind: "col" | "row") =>
      page.elementLocator(get(`.pluto-table-frame__add-${kind}`));
    const field = (kind: "col" | "row") => control(kind).getByRole("textbox");
    const add = (kind: "col" | "row") => control(kind).getByRole("button");
    const size = ({ rows, columns }: table.Table) => ({
      row: rows.length,
      col: columns.length,
    });

    it.each(LIMIT)(
      "should show the limit of a %s and add nothing on a click over it",
      async (kind, message) => {
        const { retrieve } = await setup();
        const before = box.construct(get(".pluto-table"));
        await userEvent.fill(field(kind), "101");
        await userEvent.click(add(kind));
        const alert = page.getByRole("alert");
        await expect.element(alert).toHaveTextContent(message);
        await expect.element(field(kind)).toHaveValue("101");
        await expect.element(field(kind)).toHaveFocus();
        await expect.element(field(kind)).toHaveAccessibleDescription(message);
        await expect.element(field(kind)).toBeInvalid();
        expect(box.construct(get(".pluto-table"))).toEqual(before);
        const windowBox = box.construct(0, 0, window.innerWidth, window.innerHeight);
        expect(box.contains(windowBox, box.construct(alert.element()))).toBe(true);
        // The table takes the next add, so the one over the limit had its time to land.
        await userEvent.fill(field(kind), "1");
        await userEvent.click(add(kind));
        await expect
          .poll(async () => size(await retrieve()))
          .toEqual({ row: 3, col: 2, [kind]: kind === "row" ? 4 : 3 });
        await expect.element(alert).not.toBeInTheDocument();
      },
    );

    it.each(LIMIT)("should add 100 of a %s at once", async (kind) => {
      const { retrieve } = await setup();
      await userEvent.fill(field(kind), "100");
      await userEvent.click(add(kind));
      await expect
        .poll(async () => size(await retrieve()))
        .toEqual({ row: 3, col: 2, [kind]: kind === "row" ? 103 : 102 });
      expect(page.getByRole("alert").query()).toBeNull();
      await expect.element(field(kind)).toHaveValue("1");
    });

    it.each([
      ["Enter", async () => await userEvent.keyboard("{Enter}")],
      ["a blur", async () => await userEvent.click(cellOf("a1"))],
    ])("should show the limit on %s until the count is valid", async (_, commit) => {
      await setup();
      const alert = page.getByRole("alert");
      await userEvent.fill(field("row"), "500");
      expect(alert.query()).toBeNull();
      await commit();
      await expect.element(alert).toBeVisible();
      await userEvent.fill(field("row"), "50");
      await userEvent.keyboard("{Enter}");
      await expect.element(alert).not.toBeInTheDocument();
      await expect.element(field("row")).toBeValid();
      await expect.element(field("row")).toHaveValue("50");
    });

    it("should leave Escape to the table after a blur", async () => {
      const { onSelectionChange } = await setup();
      const alert = page.getByRole("alert");
      await userEvent.fill(field("row"), "500");
      await userEvent.click(cellOf("a1"));
      await expect.element(alert).toBeVisible();
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a1"]);
      await userEvent.keyboard("{Escape}");
      await expect.poll(() => onSelectionChange).toHaveBeenLastCalledWith([]);
      await expect.element(alert).not.toBeInTheDocument();
    });

    it("should close the message on Escape in the field", async () => {
      await setup();
      const alert = page.getByRole("alert");
      await userEvent.fill(field("row"), "500");
      await userEvent.keyboard("{Enter}");
      await expect.element(alert).toBeVisible();
      await userEvent.keyboard("{Escape}");
      await expect.element(alert).not.toBeInTheDocument();
    });

    it("should show a dismissed message again on a focus of the field", async () => {
      await setup();
      const alert = page.getByRole("alert");
      await userEvent.fill(field("row"), "500");
      await userEvent.keyboard("{Enter}");
      await expect.element(alert).toBeVisible();
      await userEvent.click(cellOf("a1"));
      await expect.element(alert).not.toBeInTheDocument();
      await expect.element(field("row")).toBeInvalid();
      await userEvent.click(field("row"));
      await expect.element(alert).toBeVisible();
    });
  });
});
