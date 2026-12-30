// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as clientColor, DataType, table } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  holdChanges,
  spyOnSend,
  trackRequests,
  waitForCacheCurrent,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  type border,
  box,
  color,
  id,
  type runtime,
  scheduler,
  xy,
} from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import type { z } from "zod";

import { Color } from "@/color";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { Indicator } from "@/table/indicator";
import { ValueFactory } from "@/table/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const SURFACE_WIDTH = 1000;
const SURFACE_HEIGHT = 600;
const COL_SIZE = 72;
const ROW_SIZE = 36;
// A value cell that draws its text in a fixed color.
const VALUE_CONFIG = {
  variant: "readout",
  level: "h5",
  textColor: { type: "fixed", value: "#000000" },
} as const;

// The cells sit in the center, and the indicators hang outside them.
const expectedOffset = (contentWidth: number, contentHeight: number) => ({
  x: Math.floor((SURFACE_WIDTH - contentWidth) / 2) - Indicator.SIZE,
  y: Math.floor((SURFACE_HEIGHT - contentHeight) / 2) - Indicator.SIZE,
});

const RECT = mockBoundingClientRect(0, 0, SURFACE_WIDTH, SURFACE_HEIGHT)();

// A browser can omit a zero y from `translate()`, so specs compare offsets.
const TRANSLATE = /translate\((-?[\d.]+)px(?:, (-?[\d.]+)px)?\)/;

const offsetOf = (transform: string | undefined): xy.XY => {
  const m = TRANSLATE.exec(transform ?? "");
  return m == null ? xy.ZERO : { x: Number(m[1]), y: Number(m[2] ?? 0) };
};

/** Where a table starts in its container. */
const startOf = ({ style }: HTMLElement): xy.XY => ({
  x: parseFloat(style.marginLeft) || 0,
  y: parseFloat(style.marginTop) || 0,
});

const THEME = Theming.themeZ.parse(Theming.SYNNAX_THEMES.synnaxLight);
const RADIUS = THEME.sizes.border.radius.small * THEME.sizes.base;

const loadTable = async (
  wrapper: React.FC<PropsWithChildren>,
  key: table.Key,
): Promise<void> => {
  await renderResolved(() => Table.useEnsure({ key }), wrapper);
};

// The @juggle polyfill reads computed styles, which jsdom leaves empty, so it
// never reports a size. useResize measures with getBoundingClientRect and
// ignores the entries, so notifying is enough.
class ImmediateResizeObserver {
  constructor(private readonly notify: () => void) {}
  observe(): void {
    this.notify();
  }
  unobserve(): void {}
  disconnect(): void {}
}

describe("Table", () => {
  let wrapper: React.FC<PropsWithChildren>;
  let key: table.Key;
  let recorder: canvasTest.Recorder;

  const createWrapper = async (viewer = client) =>
    await createAsyncSynnaxWrapper({
      client: viewer,
      additionalRegistry: {
        ...aetherTable.REGISTRY,
        ...value.REGISTRY,
        ...bandStrip.REGISTRY,
        ...setpoint.REGISTRY,
        ...button.REGISTRY,
        ...stateIndicator.REGISTRY,
      },
      renderContext: recorder,
      telemFactories: [new ValueFactory()],
      controlled: true,
    });

  beforeEach(async () => {
    vi.stubGlobal("ResizeObserver", ImmediateResizeObserver);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(RECT);
    recorder = canvasTest.record();
    wrapper = await createWrapper();
    const project = await client.projects.create({ name: `center ${id.create()}` });
    // A value cell, not a text cell: value is the variant that draws on the
    // canvas, so its recorded draw calls pin the centering offset into the
    // canvas path alongside the DOM margin.
    const created = await client.tables.create({
      project: project.key,
      name: "center_table",
      rows: [
        { key: "r0", size: ROW_SIZE, cells: [{ key: "a", config: VALUE_CONFIG }] },
      ],
      columns: [{ size: COL_SIZE }],
    });
    key = created.key;
    await loadTable(wrapper, key);
  });

  afterEach(() => vi.restoreAllMocks());

  const renderTable = (centered: boolean) => {
    const Wrapped = (): ReactElement => (
      <Table.Suspended tableKey={key}>
        <Table.Table centered={centered} visible />
      </Table.Suspended>
    );
    const { container } = render(<Wrapped />, { wrapper });
    const query = (selector: string) => (): HTMLElement => {
      const el = container.querySelector<HTMLElement>(selector);
      if (el == null) throw new Error(`${selector} did not render`);
      return el;
    };
    return {
      frame: query(".pluto-table-frame"),
      scroller: query(".pluto-table-surface__scroll"),
      probe: query(".pluto-table-surface__canvas"),
    };
  };

  const resizeRow = async (size: number): Promise<void> => {
    const { result } = renderHook(() => Table.useDispatch(), { wrapper });
    await act(async () => {
      await result.current.dispatchAsync({
        key,
        actions: [table.resizeRow({ key: "r0", size })],
      });
    });
  };

  // The recorder captures loop.set but never runs the loop, so drive the
  // latest requested render by hand; the table then renders its cells.
  const pumpRender = (): void => {
    const request = recorder.loopCalls.at(-1)?.args[0] as
      { render: () => unknown } | undefined;
    if (request == null) throw new Error("no render was requested");
    request.render();
  };

  const scissors = (): canvasTest.Call[] =>
    recorder.upper2d.calls.filter((c) => c.op === "scissor");

  const lastScissor = (): canvasTest.Call => {
    const scissor = scissors().at(-1);
    if (scissor == null) throw new Error("no cell draw was recorded");
    return scissor;
  };

  // The value cell clips its canvas draw to its own box, so the latest scissor
  // call on the upper2d canvas carries the box the cell last drew at.
  const lastCellBox = (): box.Box => lastScissor().args[0] as box.Box;

  const drawnAt = (): xy.XY => {
    const set = recorder.upper2d.raw.calls.findLast((c) => c.op === "setTransform");
    if (set == null) throw new Error("no cell draw was recorded");
    // The recorder's device pixel ratio is 1, so the matrix maps drawing units.
    const [kx, , , ky, tx, ty] = set.args as number[];
    const { x, y } = box.topLeft(lastCellBox());
    return { x: kx * x + tx, y: ky * y + ty };
  };

  const expectPlacement = async (
    frame: () => HTMLElement,
    offset: xy.XY,
    rowSize: number = ROW_SIZE,
  ) =>
    await waitFor(() => {
      expect(startOf(frame())).toEqual(offset);
      pumpRender();
      const b = lastCellBox();
      const origin = { x: Indicator.SIZE, y: Indicator.SIZE };
      expect(drawnAt()).toEqual(xy.translate(offset, origin));
      // The table places the cell, so a cell that moves does not render again.
      expect(box.topLeft(b)).toEqual(xy.ZERO);
      expect(box.dims(b)).toEqual({ width: COL_SIZE, height: rowSize });
    });

  describe("centering", () => {
    it("leaves an uncentered table untranslated", async () => {
      const { frame } = renderTable(false);
      await expectPlacement(frame, xy.ZERO);
    });

    it("centers on both axes when the table fits", async () => {
      const { frame } = renderTable(true);
      await expectPlacement(frame, expectedOffset(COL_SIZE, ROW_SIZE));
    });

    it("clamps to zero on an axis the table overflows", async () => {
      const { frame } = renderTable(true);
      // The indicators push a row as tall as the surface past its bottom, and the cell
      // centers its text, so the text stays in view.
      await resizeRow(SURFACE_HEIGHT);
      await expectPlacement(
        frame,
        { ...expectedOffset(COL_SIZE, SURFACE_HEIGHT), y: 0 },
        SURFACE_HEIGHT,
      );
    });

    it("recenters when the table changes size", async () => {
      const { frame } = renderTable(true);
      await expectPlacement(frame, expectedOffset(COL_SIZE, ROW_SIZE));
      await resizeRow(200);
      await expectPlacement(frame, expectedOffset(COL_SIZE, 200), 200);
    });

    it("holds the offset while the pointer is down", async () => {
      const { frame } = renderTable(true);
      const settled = expectedOffset(COL_SIZE, ROW_SIZE);
      await expectPlacement(frame, settled);
      fireEvent.pointerDown(frame());
      await resizeRow(200);
      expect(startOf(frame())).toEqual(settled);
      // The cell grew but its origin must stay held with the frame.
      await expectPlacement(frame, settled, 200);
      fireEvent.pointerUp(window);
      await expectPlacement(frame, expectedOffset(COL_SIZE, 200), 200);
    });

    it("releases the held offset on pointer cancellation", async () => {
      const { frame } = renderTable(true);
      await expectPlacement(frame, expectedOffset(COL_SIZE, ROW_SIZE));
      fireEvent.pointerDown(frame());
      await resizeRow(200);
      fireEvent.pointerCancel(window);
      await expectPlacement(frame, expectedOffset(COL_SIZE, 200), 200);
    });
  });

  describe("scrolling", () => {
    const ORIGIN: xy.XY = { x: Indicator.SIZE, y: Indicator.SIZE };

    const scrollTo = (scroller: () => HTMLElement, to: xy.XY): void => {
      const el = scroller();
      el.scrollLeft = to.x;
      el.scrollTop = to.y;
      fireEvent.scroll(el);
    };

    const expectDrawnAt = async (expected: xy.XY) =>
      await waitFor(() => {
        pumpRender();
        expect(drawnAt()).toEqual(expected);
      });

    it("measures the region from outside the scroll container", () => {
      const { scroller, probe } = renderTable(false);
      expect(scroller().contains(probe())).toBe(false);
    });

    it("shifts drawn values by the scroll offset", async () => {
      const { scroller } = renderTable(false);
      await expectDrawnAt(ORIGIN);
      scrollTo(scroller, { x: 10, y: 20 });
      await expectDrawnAt({ x: ORIGIN.x - 10, y: ORIGIN.y - 20 });
    });
  });

  describe("keys", () => {
    const BINDINGS = { [Table.ERASE_COMMAND]: ["Delete", "Backspace"] };

    // Undo is a tab-wide action, so it runs while the focus is outside the table.
    const pressUndo = (): void => {
      fireEvent.keyDown(document.body, { code: "KeyZ", key: "z", ctrlKey: true });
    };

    const pressDelete = (): void => {
      fireEvent.keyDown(document.activeElement ?? document.body, {
        code: "Delete",
        key: "Delete",
      });
    };

    const createTextTable = async (): Promise<table.Key> => {
      const project = await client.projects.create({ name: `undo ${id.create()}` });
      const created = await client.tables.create({
        project: project.key,
        name: "undo_table",
        rows: [
          {
            key: "r0",
            size: ROW_SIZE,
            cells: [{ key: "a", config: { variant: "text", value: "before" } }],
          },
        ],
        columns: [{ size: COL_SIZE }],
      });
      await loadTable(wrapper, created.key);
      return created.key;
    };

    it("should send a text edit as a path action into the cell", async () => {
      const textKey = await createTextTable();
      const c = render(
        <Table.Suspended tableKey={textKey}>
          <Table.Table editable visible />
        </Table.Suspended>,
        { wrapper },
      );
      const text = await c.findByText("before");
      const send = spyOnSend(client);
      fireEvent.dblClick(text);
      text.innerText = "after";
      fireEvent.keyDown(text, { key: "Enter" });
      await waitFor(() =>
        expect(dispatchesTo(send, "/table/dispatch", textKey)[0]).toMatchObject({
          actions: [
            {
              type: "set",
              set: {
                path: ["rows", "r0", "cells", "a", "config", "value"],
                value: "after",
              },
            },
          ],
        }),
      );
      await waitFor(async () =>
        expect(
          (await client.tables.retrieve(textKey)).rows[0].cells[0].config,
        ).toMatchObject({
          value: "after",
        }),
      );
    });

    const renderEdited = async (editable: boolean) => {
      const textKey = await createTextTable();
      const c = render(
        <Shortcut.Provider bindings={BINDINGS} os="Linux">
          <Table.Suspended tableKey={textKey}>
            <Table.Table editable={editable} visible />
          </Table.Suspended>
        </Shortcut.Provider>,
        { wrapper },
      );
      const { result } = renderHook(() => Table.useDispatch(), { wrapper });
      await waitFor(() => expect(c.getByText("before")).toBeTruthy());
      await act(async () => {
        await result.current.dispatchAsync({
          key: textKey,
          actions: [
            table.setCell({
              cell: { key: "a", config: { variant: "text", value: "after" } },
            }),
          ],
        });
      });
      await waitFor(() => expect(c.getByText("after")).toBeTruthy());
      return c;
    };

    it("should undo an edit while the focus sits outside the table", async () => {
      const c = await renderEdited(true);
      act(pressUndo);
      await waitFor(() => expect(c.getByText("before")).toBeTruthy());
    });

    it("should withhold undo from a table that is not editable", async () => {
      const c = await renderEdited(false);
      act(pressUndo);
      await act(async () => {});
      expect(c.getByText("after")).toBeTruthy();
    });

    const renderSelected = async () => {
      const textKey = await createTextTable();
      const c = render(
        <Shortcut.Provider bindings={BINDINGS} os="Linux">
          <button>Outside</button>
          <Table.Suspended tableKey={textKey}>
            <Table.Table editable visible selected={["a"]} />
          </Table.Suspended>
        </Shortcut.Provider>,
        { wrapper },
      );
      await waitFor(() => expect(c.getByText("before")).toBeTruthy());
      return c;
    };

    it("should erase the selected cells on Delete while the table has the focus", async () => {
      const c = await renderSelected();
      const tableEl = c.container.querySelector("table");
      if (tableEl == null) throw new Error("no table rendered");
      act(() => tableEl.focus());
      act(pressDelete);
      await waitFor(() => expect(c.queryByText("before")).toBeNull());
    });

    // renderLeftRight renders an editable table of one row: cell a holds "left", and
    // cell b holds "right".
    const renderLeftRight = async (
      name: string,
      os: runtime.OS = "Linux",
      selected?: string[],
    ) => {
      const project = await client.projects.create({ name });
      const created = await client.tables.create({
        project: project.key,
        name: `${name}_table`,
        rows: [
          {
            key: "r0",
            size: ROW_SIZE,
            cells: [
              { key: "a", config: { variant: "text", value: "left" } },
              { key: "b", config: { variant: "text", value: "right" } },
            ],
          },
        ],
        columns: [{ size: COL_SIZE }, { size: COL_SIZE }],
      });
      await loadTable(wrapper, created.key);
      const onSelectionChange = vi.fn();
      const c = render(
        <Shortcut.Provider os={os}>
          <Table.Suspended tableKey={created.key}>
            <Table.Table
              editable
              visible
              selected={selected}
              onSelectionChange={onSelectionChange}
            />
          </Table.Suspended>
        </Shortcut.Provider>,
        { wrapper },
      );
      return {
        c,
        key: created.key,
        onSelectionChange,
        text: await c.findByText("left"),
      };
    };

    describe("modifier clicks", () => {
      // A contextmenu event opens the menu, which needs the popover API that jsdom
      // lacks.
      const stubPopover = (): void => {
        for (const method of ["showPopover", "hidePopover"] as const) {
          if (method in HTMLElement.prototype) continue;
          Object.defineProperty(HTMLElement.prototype, method, {
            configurable: true,
            value: () => {},
          });
          onTestFinished(() => {
            Reflect.deleteProperty(HTMLElement.prototype, method);
          });
        }
      };

      it("should leave the selection alone on a Control click on macOS", async () => {
        const { c, onSelectionChange, text } = await renderLeftRight(
          "mac_ctrl",
          "macOS",
        );
        fireEvent.click(text);
        onSelectionChange.mockClear();
        fireEvent.click(c.getByText("right"), { ctrlKey: true });
        expect(onSelectionChange).not.toHaveBeenCalled();
      });

      it("should select a cell as a right click does on a Control click on macOS", async () => {
        const { c, onSelectionChange, text } = await renderLeftRight(
          "mac_menu",
          "macOS",
        );
        stubPopover();
        fireEvent.click(text);
        fireEvent.contextMenu(c.getByText("right"), { ctrlKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["b"]);
      });

      it("should toggle a cell on a Command click on macOS", async () => {
        const { c, onSelectionChange } = await renderLeftRight("mac_cmd", "macOS", [
          "a",
        ]);
        fireEvent.click(c.getByText("right"), { metaKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      });

      it("should toggle a cell on a Control click off macOS", async () => {
        const { c, onSelectionChange } = await renderLeftRight("linux_ctrl", "Linux", [
          "a",
        ]);
        fireEvent.click(c.getByText("right"), { ctrlKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      });

      it("should leave the selection alone on a Control click of an indicator on macOS", async () => {
        const { c, onSelectionChange, text } = await renderLeftRight(
          "mac_ctrl_indicator",
          "macOS",
        );
        fireEvent.click(text);
        onSelectionChange.mockClear();
        fireEvent.click(c.getByText("B"), { ctrlKey: true });
        fireEvent.click(c.getByText("1"), { ctrlKey: true });
        expect(onSelectionChange).not.toHaveBeenCalled();
      });

      it("should select a row as a right click does on a Control click on macOS", async () => {
        const { c, onSelectionChange, text } = await renderLeftRight(
          "mac_menu_row",
          "macOS",
        );
        stubPopover();
        fireEvent.click(text);
        fireEvent.contextMenu(c.getByText("1"), { ctrlKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      });

      it("should add a column on a Command click on macOS", async () => {
        const { c, onSelectionChange } = await renderLeftRight("mac_cmd_col", "macOS", [
          "a",
        ]);
        fireEvent.click(c.getByText("B"), { metaKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      });

      it("should add a column on a Control click off macOS", async () => {
        const { c, onSelectionChange } = await renderLeftRight(
          "linux_ctrl_col",
          "Linux",
          ["a"],
        );
        fireEvent.click(c.getByText("B"), { ctrlKey: true });
        expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      });
    });

    it("should leave arrow keys to the text of a cell under edit", async () => {
      const { onSelectionChange, text } = await renderLeftRight("arrows");
      fireEvent.click(text);
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a"]);
      fireEvent.dblClick(text);
      onSelectionChange.mockClear();
      const notPrevented = fireEvent.keyDown(text, { key: "ArrowRight" });
      expect(notPrevented).toBe(true);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should move to the next cell on Tab from the text of a cell under edit", async () => {
      const { c, key, onSelectionChange, text } = await renderLeftRight("tab");
      fireEvent.click(text);
      fireEvent.dblClick(text);
      await waitFor(() => expect(text.getAttribute("contenteditable")).toBe("true"));
      const send = spyOnSend(client);
      text.innerText = "edited";
      const notPrevented = fireEvent.keyDown(text, { key: "Tab" });
      expect(notPrevented).toBe(false);
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b"]);
      expect(document.activeElement).toBe(c.container.querySelector("table"));
      await waitFor(() =>
        expect(dispatchesTo(send, "/table/dispatch", key)[0]).toMatchObject({
          actions: [{ type: "set", set: { value: "edited" } }],
        }),
      );
    });

    it("should leave the cells alone on Delete while the focus is elsewhere", async () => {
      const c = await renderSelected();
      act(() => c.getByText("Outside").focus());
      act(pressDelete);
      await act(async () => {});
      expect(c.getByText("before")).toBeTruthy();
    });
  });

  describe("adding rows", () => {
    it("should add a whole number of rows when the user types a fraction", async () => {
      const c = render(
        <Table.Suspended tableKey={key}>
          <Table.Table editable visible />
        </Table.Suspended>,
        { wrapper },
      );
      const control = await waitFor(() => {
        const el = c.container.querySelector<HTMLElement>(
          ".pluto-table-frame__add-row",
        );
        if (el == null) throw new Error("the add row control did not render");
        return el;
      });
      const input = control.querySelector("input");
      const button = control.querySelector("button");
      if (input == null || button == null) throw new Error("the control is incomplete");
      fireEvent.change(input, { target: { value: "2.4" } });
      fireEvent.blur(input);
      fireEvent.click(button);
      await waitFor(async () =>
        expect((await client.tables.retrieve(key)).rows).toHaveLength(3),
      );
    });
  });

  describe("cell format", () => {
    const SOLID = table.lineZ.parse({});
    const THICK = table.lineZ.parse({ width: 3 });
    const RED = { type: "fixed", value: color.construct("#ff0000") } as const;
    const EDGES = { left: SOLID, right: SOLID, top: SOLID };

    interface CellInput extends Partial<Pick<table.Cell, "fillColor" | "borders">> {
      config: z.input<typeof table.cellConfigZ>;
    }

    const createReadout = async () => {
      const { key: channel } = await client.channels.create({
        name: `format_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      return { variant: "readout", channel, units: "psi" } as const;
    };

    const HEADER: CellInput = { config: { variant: "text", value: "Tank" } };

    // Creates a table from a grid of cells, and renders it while it is edited.
    const renderGrid = async (grid: CellInput[][]) => {
      const project = await client.projects.create({ name: id.create() });
      const created = await client.tables.create({
        project: project.key,
        name: "format",
        rows: grid.map((cells, y) => ({
          key: `r${y}`,
          size: 40 + y,
          cells: cells.map((cell, x) => ({ key: `${y}-${x}`, borders: {}, ...cell })),
        })),
        columns: grid[0].map((_, x) => ({ key: `c${x}`, size: 90 + x })),
      });
      await loadTable(wrapper, created.key);
      const { container } = render(
        <Table.Suspended tableKey={created.key}>
          <Table.Table editable visible />
        </Table.Suspended>,
        { wrapper },
      );
      const retrieve = async () => await client.tables.retrieve(created.key);
      return {
        container,
        retrieve,
        add: async (axis: "row" | "col"): Promise<table.Table> => {
          const button = await waitFor(() => {
            const el = container.querySelector(
              `.pluto-table-frame__add-${axis} button`,
            );
            if (el == null) throw new Error("the control did not render");
            return el;
          });
          const lines = axis === "row" ? "rows" : "columns";
          fireEvent.click(button);
          return await waitFor(async () => {
            const next = await retrieve();
            expect(next[lines]).toHaveLength(created[lines].length + 1);
            return next;
          });
        },
      };
    };

    const drawn = ({ borders }: table.Cell): table.Borders =>
      Object.fromEntries(Object.entries(borders).filter(([, line]) => line != null));

    it("should add a row like the last one, with no text and no channel", async () => {
      const config = await createReadout();
      const { add } = await renderGrid([
        [HEADER, HEADER],
        [{ ...HEADER, fillColor: RED, borders: EDGES }, { config }],
      ]);
      const { rows } = await add("row");
      expect(rows[2].size).toBe(rows[1].size);
      const [text, readout] = rows[2].cells;
      expect(text).toMatchObject({ config: { variant: "text", value: "" } });
      expect(text.fillColor).toEqual(RED);
      expect(drawn(text)).toEqual({ left: SOLID, right: SOLID });
      expect(readout.config).toMatchObject({ ...config, channel: 0 });
    });

    it("should add a column like the last one", async () => {
      const config = await createReadout();
      const { add } = await renderGrid([
        [HEADER, { ...HEADER, borders: { bottom: THICK, left: SOLID } }],
        [HEADER, { config, fillColor: RED }],
      ]);
      const { rows, columns } = await add("col");
      expect(columns[2].size).toBe(columns[1].size);
      const [header, readout] = rows.map(({ cells }) => cells[2]);
      expect(drawn(header)).toEqual({ bottom: THICK });
      expect(readout).toMatchObject({ config: { ...config, channel: 0 } });
      expect(readout.fillColor).toEqual(RED);
    });

    it("should move the outer line to a new last row and column", async () => {
      const grid = [
        [HEADER, { ...HEADER, borders: { right: THICK } }],
        [
          { ...HEADER, borders: { bottom: THICK } },
          { ...HEADER, borders: { right: THICK, bottom: THICK } },
        ],
      ];
      const { add } = await renderGrid(grid);
      const bordersOf = (t: table.Table) => t.rows.map((r) => r.cells.map(drawn));
      expect(bordersOf(await add("row"))).toEqual([
        [{}, { right: THICK }],
        [{}, { right: THICK }],
        [{ bottom: THICK }, { right: THICK, bottom: THICK }],
      ]);
      expect(bordersOf(await add("col"))).toEqual([
        [{}, {}, { right: THICK }],
        [{}, {}, { right: THICK }],
        [{ bottom: THICK }, { bottom: THICK }, { right: THICK, bottom: THICK }],
      ]);
    });

    it("should leave the line under a lone header in place", async () => {
      const { add } = await renderGrid([[{ ...HEADER, borders: { bottom: THICK } }]]);
      const { rows } = await add("row");
      expect(rows.map(({ cells }) => drawn(cells[0]))).toEqual([{ bottom: THICK }, {}]);
    });

    it("should leave the line beside a lone column in place", async () => {
      const { add } = await renderGrid([[{ ...HEADER, borders: { right: THICK } }]]);
      const { rows } = await add("col");
      expect(rows[0].cells.map(drawn)).toEqual([{ right: THICK }, {}]);
    });

    it("should repaint a cell when its named fill changes", async () => {
      const named = await client.colors.create({ name: id.create(), light: "#123456" });
      const { container } = await renderGrid([
        [{ ...HEADER, fillColor: { type: "named", key: named.key } }],
      ]);
      const fill = (): string | undefined =>
        container.querySelector<HTMLElement>("[id='0-0']")?.style.backgroundColor;
      await waitFor(() => expect(fill()).toBe("rgb(18, 52, 86)"));
      await client.colors.dispatch(
        named.key,
        clientColor.set({ path: ["light"], value: color.construct("#654321") }),
      );
      await waitFor(() => expect(fill()).toBe("rgb(101, 67, 33)"));
    });

    it("should keep a line when its named color is deleted", async () => {
      const named = await client.colors.create({ name: id.create(), light: "#123456" });
      const bottom = { ...THICK, color: { type: "named", key: named.key } } as const;
      const { container, retrieve } = await renderGrid([
        [{ ...HEADER, borders: { bottom } }],
      ]);
      const line = (): string | null | undefined =>
        container
          .querySelector(".pluto-table-borders__line:not([class*='--grid'])")
          ?.getAttribute("style");
      await waitFor(() => expect(line()).toBe("--pluto-table-line: #123456;"));
      await client.colors.delete(named.key);
      await waitFor(async () => {
        const [{ cells }] = (await retrieve()).rows;
        expect(cells[0].borders.bottom?.color).toEqual({
          type: "fixed",
          value: color.construct("#123456"),
        });
      });
      expect(line()).toBe("--pluto-table-line: #123456;");
    });
  });

  describe("corner radius", () => {
    const SQUARE = { topLeft: 0, topRight: 0, bottomRight: 0, bottomLeft: 0 };
    const corner = (name: keyof border.Radius): Record<string, number> => ({
      ...SQUARE,
      [name]: RADIUS,
    });

    // Renders a fresh grid of value cells and returns the clip radius each one drew
    // with, in row-major order.
    const renderGrid = async (
      name: string,
      rows: number,
      cols: number,
      showIndicators: boolean,
    ): Promise<unknown[]> => {
      const rowSpecs = Array.from({ length: rows }, (_, r) => ({
        size: ROW_SIZE,
        cells: Array.from({ length: cols }, (_, c) => ({
          key: `${r}-${c}`,
          config: table.cellConfigZ.parse(VALUE_CONFIG),
        })),
      }));
      const project = await client.projects.create({ name });
      const created = await client.tables.create({
        project: project.key,
        name: `${name}_table`,
        rows: rowSpecs,
        columns: Array.from({ length: cols }, () => ({ size: COL_SIZE })),
      });
      await loadTable(wrapper, created.key);
      const Wrapped = (): ReactElement => (
        <Table.Suspended tableKey={created.key}>
          <Table.Table visible showIndicators={showIndicators} />
        </Table.Suspended>
      );
      render(<Wrapped />, { wrapper });
      let radii: unknown[] = [];
      await waitFor(() => {
        pumpRender();
        // One scissor per cell, so the last rows * cols are this render's.
        radii = scissors()
          .slice(-rows * cols)
          .map((c) => c.args[2]);
        expect(radii).toHaveLength(rows * cols);
      });
      return radii;
    };

    // CSS rounds the table's outer corners on the corner <td>, so a cell that draws a
    // sparkline to its edge has to clip to the same radius or it fills the corner
    // square. The indicators hold the first row and column when shown, leaving the
    // bottom-right cell as the only data cell at a corner.
    it("rounds only the bottom-right cell when the indicators are shown", async () => {
      const radii = await renderGrid("indicated", 2, 2, true);
      expect(radii).toEqual([SQUARE, SQUARE, SQUARE, corner("bottomRight")]);
    });

    it("rounds all four corners when the indicators are hidden", async () => {
      const radii = await renderGrid("bare", 2, 3, false);
      expect(radii).toEqual([
        corner("topLeft"),
        undefined,
        corner("topRight"),
        corner("bottomLeft"),
        undefined,
        corner("bottomRight"),
      ]);
    });
  });

  describe("renders", () => {
    const INDICES = [0, 1, 2];

    const Source = (): ReactElement => {
      const haul = Haul.useContext();
      const items = [Cell.createHaulItem("readout")];
      return <button onClick={() => haul?.start(Haul.ZERO_ITEM, items)}>Drag</button>;
    };

    // The table hides its indicators, so all four of its corners are round. Returns the
    // keys of the cells whose content renders for each new set of props.
    const renderCounted = async (
      props: Partial<Table.TableProps>,
      variant: Cell.Variant = "text",
      fillColor?: clientColor.Ref,
    ) => {
      const project = await client.projects.create({ name: `renders ${id.create()}` });
      const { key: tableKey } = await client.tables.create({
        project: project.key,
        name: "renders_table",
        rows: INDICES.map((y) => ({
          size: ROW_SIZE,
          cells: INDICES.map((x) => ({
            key: `${y}${x}`,
            config: { variant },
            fillColor,
          })),
        })),
        columns: INDICES.map(() => ({ size: COL_SIZE })),
      });
      // A color that another spec file saves in the Core renders every text cell. The
      // table hears of no change once it is loaded, so no such render counts.
      const viewer = createTestClient();
      const changes = holdChanges(viewer);
      const requests = trackRequests(viewer);
      const wrapper = await createWrapper(viewer);
      await loadTable(wrapper, tableKey);
      const cell = vi.spyOn(Cell.REGISTRY[variant], "Content");
      const rendered = (): string[] => cell.mock.calls.map(([{ cellKey }]) => cellKey);
      const element = (props: Partial<Table.TableProps>): ReactElement => (
        <Haul.Provider>
          <Source />
          <Table.Suspended tableKey={tableKey}>
            <Table.Table visible showIndicators={false} {...props} />
          </Table.Suspended>
        </Haul.Provider>
      );
      const { rerender } = render(element(props), { wrapper });
      await waitFor(() => expect(new Set(rendered()).size).toBe(9));
      await waitForCacheCurrent(viewer);
      changes.engage();
      // The last change can still start a request, so one idle look is not enough.
      let idle = 0;
      await waitFor(() => {
        idle = requests.idle() ? idle + 1 : 0;
        expect(idle).toBeGreaterThan(1);
      });
      const rerenderWith = (next: Partial<Table.TableProps>): string[] => {
        cell.mockClear();
        rerender(element(next));
        return rendered();
      };
      const edit = async (key: string): Promise<string[]> => {
        cell.mockClear();
        const config = { ...Cell.defaultConfig("text"), value: "edited" };
        await act(
          async () =>
            await viewer.tables.dispatch(
              tableKey,
              table.setCell({ cell: { key, config } }),
            ),
        );
        expect(await screen.findByText("edited")).toBeTruthy();
        return [...new Set(rendered())];
      };
      const renderedFor = (change: () => void): string[] => {
        cell.mockClear();
        act(change);
        return [...new Set(rendered())];
      };
      return { rerender: rerenderWith, edit, renderedFor };
    };

    it.each([false, true])(
      "should render the content of no cell when the selection moves with editable %s",
      async (editable) => {
        const props = {
          editable,
          showIndicators: editable,
          onSelectionChange: vi.fn(),
        };
        const { rerender } = await renderCounted({ ...props, selected: ["11"] });
        expect(rerender({ ...props, selected: ["12"] })).toEqual([]);
        expect(document.querySelector(".pluto-table__cell.lyra--selected")?.id).toEqual(
          "12",
        );
      },
    );

    it("should render no readout when editing starts", async () => {
      const { rerender } = await renderCounted({ editable: false }, "readout");
      expect(rerender({ editable: true })).toEqual([]);
    });

    it("should render no cell when the table moves in its container", async () => {
      const { rerender } = await renderCounted({ centered: false });
      expect(rerender({ centered: true })).toEqual([]);
    });

    it.each(["00", "01", "11", "21", "22"])(
      "should render only cell %s on an edit of it",
      async (key) => {
        const { edit } = await renderCounted({});
        expect(await edit(key)).toEqual([key]);
      },
    );

    it.each(Cell.variantZ.options)(
      "should render no %s cell when a color that no cell uses changes",
      async (variant) => {
        const { key } = await client.colors.create({
          name: id.create(),
          light: "#123456",
        });
        const fill = { type: "fixed", value: color.construct("#ff0000") } as const;
        const { rerender, renderedFor } = await renderCounted({}, variant, fill);
        const { result } = renderHook(() => Color.useResultList({}), { wrapper });
        const light = () => result.current.data?.find((c) => c.key === key)?.light;
        await waitFor(() => expect(light()).toBeDefined());
        const next = color.construct("#654321");
        let sent: Promise<boolean> | undefined;
        // A control renders again when its state arrives. This flushes such a render,
        // so the next one comes from the color alone.
        rerender({});
        const rendered = renderedFor(() => {
          sent = client.colors.dispatch(
            key,
            clientColor.set({ path: ["light"], value: next }),
          );
        });
        expect(light()).toEqual(next);
        expect(rendered).toEqual([]);
        await sent;
      },
    );

    // Counts how often an edit of one cell reads the table from the cache.
    const countReads = async (columns: number): Promise<number> => {
      const project = await client.projects.create({ name: `reads ${id.create()}` });
      const { key: tableKey } = await client.tables.create({
        project: project.key,
        name: "reads_table",
        rows: [
          {
            size: ROW_SIZE,
            cells: Array.from({ length: columns }, (_, x) => ({
              key: `c${x}`,
              config: { variant: "text" },
            })),
          },
        ],
        columns: Array.from({ length: columns }, () => ({ size: COL_SIZE })),
      });
      await loadTable(wrapper, tableKey);
      const { container, unmount } = render(
        <Table.Suspended tableKey={tableKey}>
          <Table.Table visible />
        </Table.Suspended>,
        { wrapper },
      );
      await waitFor(() =>
        expect(container.querySelectorAll(".pluto-table__cell")).toHaveLength(columns),
      );
      const watch = vi.spyOn(client.tables, "watch");
      const config = { ...Cell.defaultConfig("text"), value: "edited" };
      await act(
        async () =>
          await client.tables.dispatch(
            tableKey,
            table.setCell({ cell: { key: "c0", config } }),
          ),
      );
      expect(await screen.findByText("edited")).toBeTruthy();
      const reads = watch.mock.calls.filter(([key]) => key === tableKey).length;
      watch.mockRestore();
      unmount();
      return reads;
    };

    it("should not read the table more often for an edit when it has more columns", async () => {
      const reads = await countReads(2);
      expect(reads).toBeGreaterThan(0);
      expect(await countReads(40)).toBeLessThan(reads * 2);
    });

    it("should render no cell while a cell type drags over the table", async () => {
      await renderCounted({ editable: true, onChangeVariant: vi.fn() });
      const cell = vi.mocked(Cell.REGISTRY.text.Content);
      cell.mockClear();
      fireEvent.click(screen.getByText("Drag"));
      ["00", "11"].forEach((key, x) => {
        const el = document.getElementById(key);
        assertDefined(el);
        fireEvent.dragEnter(el);
        fireEvent.dragOver(el, { screenX: x });
        expect(document.querySelectorAll(".pluto-table-drop__target")).toHaveLength(1);
      });
      expect(cell).not.toHaveBeenCalled();
    });
  });

  describe("copying text", () => {
    const PERIOD = 500;

    // Only the interval that reads the values is under the control of the spec.
    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    });

    afterEach(() => vi.useRealTimers());

    // Renders one selected number, whose channel reads 12.5.
    const renderNumber = async (props: Partial<Table.TableProps> = {}) => {
      const channel = await client.channels.create({
        name: `copied_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { factory, sources } = TelemTest.createChannels({ [channel.key]: 12.5 });
      const Wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: {
          ...aetherTable.REGISTRY,
          ...value.REGISTRY,
          ...bandStrip.REGISTRY,
        },
        renderContext: recorder,
        telemFactories: [factory],
      });
      const project = await client.projects.create({ name: `copied ${id.create()}` });
      const config = { ...VALUE_CONFIG, channel: channel.key };
      const { key: tableKey } = await client.tables.create({
        project: project.key,
        name: "copied_table",
        rows: [{ key: "r0", size: ROW_SIZE, cells: [{ key: "a", config }] }],
        columns: [{ size: COL_SIZE }],
      });
      await loadTable(Wrapper, tableKey);
      const content = vi.spyOn(Cell.REGISTRY.readout, "Content");
      const texts = vi.spyOn(aetherTable.Table.prototype, "texts");
      const createElement = (selected: string[]) => (
        <Table.Suspended tableKey={tableKey}>
          <Table.Table editable visible selected={selected} {...props} />
        </Table.Suspended>
      );
      const { container, rerender } = render(createElement(["a"]), {
        wrapper: Wrapper,
      });
      const copy = (): string | undefined => {
        const data: Record<string, string> = {};
        const el = container.querySelector(".pluto-table");
        if (el == null) return undefined;
        const setData = (type: string, text: string) => (data[type] = text);
        fireEvent.copy(el, { clipboardData: { setData } });
        return data["text/plain"];
      };
      return {
        content,
        texts,
        copy,
        select: (selected: string[]) => rerender(createElement(selected)),
        copyLater: (): string | undefined => {
          vi.advanceTimersByTime(PERIOD);
          return copy();
        },
        send: async (sample: number) =>
          await act(async () => sources.get(channel.key)?.setValue(sample)),
      };
    };

    // A table can stop to be editable while the caller still holds a selection.
    it.each([true, false])(
      "should give the live number, and render no cell for it, with editable %s",
      async (editable) => {
        const { content, copyLater, send } = await renderNumber({ editable });
        await expect.poll(copyLater).toBe("12.50");
        content.mockClear();
        await send(13);
        await expect.poll(copyLater).toBe("13.00");
        expect(content).not.toHaveBeenCalled();
      },
    );

    it("should give no old number for a cell that comes back in the selection", async () => {
      const { copy, copyLater, select, send } = await renderNumber();
      await expect.poll(copyLater).toBe("12.50");
      select([]);
      await send(13);
      select(["a"]);
      expect(copy()).toBe("");
      await expect.poll(copyLater).toBe("13.00");
    });

    it("should read no value while the page or the table is hidden", async () => {
      const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
      const { texts, copyLater } = await renderNumber();
      await expect.poll(copyLater).toBe("");
      vi.advanceTimersByTime(10 * PERIOD);
      expect(texts).not.toHaveBeenCalled();
      hidden.mockReturnValue(false);
      await expect.poll(copyLater).toBe("12.50");
    });
  });

  describe("moving rows and columns", () => {
    const translation = (el: HTMLElement | null): xy.XY =>
      el == null
        ? xy.ZERO
        : xy.translate(
            offsetOf(el.style.transform),
            startOf(el),
            translation(el.parentElement),
          );

    // Every element measures at the surface's top left, moved by the margins and the
    // translate transforms on it and its ancestors, as a browser measures it.
    beforeEach(() => {
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(
        function (this: HTMLElement) {
          const { x, y } = translation(this);
          return mockBoundingClientRect(y, x, SURFACE_WIDTH, SURFACE_HEIGHT)();
        },
      );
    });

    // Pointer positions are relative to where the cells start, one indicator in from
    // the table's corner.
    const POINTER = { pointerId: 1, button: 0, isPrimary: true };
    const at = ({ x, y }: xy.XY) => ({
      ...POINTER,
      clientX: x + Indicator.SIZE,
      clientY: y + Indicator.SIZE,
    });

    const press = (label: HTMLElement, to: xy.XY): void => {
      fireEvent.pointerDown(label, at({ x: 5, y: 5 }));
      fireEvent.pointerMove(window, at(to));
    };
    const release = (to: xy.XY): void => {
      fireEvent.pointerUp(window, at(to));
    };
    const drag = (label: HTMLElement, to: xy.XY): void => {
      press(label, to);
      release(to);
    };

    // Moves are coalesced and delivered on the next animation frame.
    const frame = async (): Promise<void> => await act(scheduler.nextFrame);

    const CELLS = [
      ["00", "01", "02"],
      ["10", "11", "12"],
      ["20", "21", "22"],
    ];

    const createGrid = async (): Promise<table.Key> => {
      const project = await client.projects.create({ name: `move ${id.create()}` });
      const created = await client.tables.create({
        project: project.key,
        name: "move_table",
        rows: CELLS.map((cells, y) => ({
          key: `r${y}`,
          size: ROW_SIZE,
          cells: cells.map((k) => ({
            key: k,
            config: { variant: "text" as const, value: `cell ${k}` },
          })),
        })),
        columns: CELLS.map((_, x) => ({ key: `c${x}`, size: COL_SIZE })),
      });
      await loadTable(wrapper, created.key);
      return created.key;
    };

    const renderGrid = async (
      tableKey: table.Key,
      editable: boolean,
      onSelectionChange?: (next: string[]) => void,
      selected?: string[],
    ) => {
      const c = render(
        <Table.Suspended tableKey={tableKey}>
          <Table.Table
            editable={editable}
            visible
            onSelectionChange={onSelectionChange}
            selected={selected}
          />
        </Table.Suspended>,
        { wrapper },
      );
      await waitFor(() => expect(c.getByText("cell 00")).toBeTruthy());
      return c;
    };

    const expectStored = async (tableKey: table.Key, cells: string[][]) =>
      await waitFor(async () => {
        const stored = await client.tables.retrieve({ key: tableKey });
        expect(stored.rows.map((r) => r.cells.map((c) => c.key))).toEqual(cells);
      });

    it("should move a column dragged past its neighbors", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      drag(c.getByText("A"), { x: 200, y: 5 });
      await expectStored(tableKey, [
        ["01", "02", "00"],
        ["11", "12", "10"],
        ["21", "22", "20"],
      ]);
    });

    it("should move a row down past its neighbor", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      drag(c.getByText("1"), { x: 5, y: 30 });
      await expectStored(tableKey, [CELLS[1], CELLS[0], CELLS[2]]);
    });

    it("should move a row up to the top", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      drag(c.getByText("3"), { x: 5, y: -60 });
      await expectStored(tableKey, [CELLS[2], CELLS[0], CELLS[1]]);
    });

    it("should move the dragged row when another session adds a row", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      press(c.getByText("1"), { x: 5, y: 30 });
      await frame();
      const NEW = ["new-0000", "new-0001", "new-0002"];
      const config = table.cellConfigZ.parse({ variant: "text", value: "cell new" });
      await client.tables.dispatch(tableKey, [
        table.addRow({
          index: 0,
          size: ROW_SIZE,
          cellTemplate: { key: "new", config },
        }),
      ]);
      await waitFor(() => expect(c.getAllByText("cell new")).toHaveLength(3));
      fireEvent.pointerMove(window, at({ x: 5, y: 70 }));
      await frame();
      release({ x: 5, y: 70 });
      await expectStored(tableKey, [NEW, CELLS[1], CELLS[0], CELLS[2]]);
    });

    it("should slide the cells to preview where a column lands", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      const transformOf = (selector: string): string => {
        const el = c.container.querySelector<HTMLElement>(selector);
        if (el == null) throw new Error(`${selector} did not render`);
        return el.style.transform;
      };
      const frameEl = () => c.container.querySelector(".pluto-table-frame");
      press(c.getByText("A"), { x: 200, y: 5 });
      await frame();
      expect(frameEl()?.classList).toContain("pluto-table-frame--moving");
      expect(offsetOf(transformOf("[id='00']"))).toEqual({ x: 144, y: 0 });
      expect(offsetOf(transformOf("[id='21']"))).toEqual({ x: -72, y: 0 });
      expect(offsetOf(transformOf("#resizer-x-c0"))).toEqual({ x: 144, y: 0 });
      expect(offsetOf(transformOf("#resizer-x-c2"))).toEqual({ x: -72, y: 0 });
      expect(transformOf("#resizer-y-r0")).toEqual("");
      expect(offsetOf(transformOf(".pluto-table-frame__move-source"))).toEqual({
        x: 144,
        y: 0,
      });
      release({ x: 200, y: 5 });
      expect(frameEl()?.classList).not.toContain("pluto-table-frame--moving");
      expect(transformOf("[id='00']")).toEqual("");
      expect(c.container.querySelector(".pluto-table-frame__move-source")).toBeNull();
    });

    it("should slide the lines of a row to preview where it lands", async () => {
      const tableKey = await createGrid();
      const path = ["rows", "r0", "cells", "00", "borders", "top"];
      const value = table.lineZ.parse({ width: 4 });
      await client.tables.dispatch(tableKey, [
        table.resizeRow({ key: "r1", size: 50 }),
        { type: "set", set: { path, value, guards: [] } },
      ]);
      const c = await renderGrid(tableKey, true);
      const lineY = (): string | null | undefined =>
        c.container.querySelector("line[stroke-width='4']")?.getAttribute("y1");
      // An outer line sits inside the table. An inner one is centered on its edge.
      expect(lineY()).toBe("2");
      press(c.getByText("1"), { x: 5, y: 60 });
      await frame();
      expect(lineY()).toBe("50");
    });

    it("should hold the landing while the pressed indicator slides", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true);
      const transform = () =>
        c.container.querySelector<HTMLElement>("[id='00']")?.style.transform;
      press(c.getByText("A"), { x: 200, y: 5 });
      await frame();
      expect(offsetOf(transform())).toEqual({ x: 144, y: 0 });
      fireEvent.pointerMove(window, at({ x: 201, y: 5 }));
      await frame();
      expect(offsetOf(transform())).toEqual({ x: 144, y: 0 });
      release({ x: 201, y: 5 });
      await expectStored(tableKey, [
        ["01", "02", "00"],
        ["11", "12", "10"],
        ["21", "22", "20"],
      ]);
    });

    it("should keep the moved cells selected through the closing click", async () => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange);
      const label = c.getByText("1");
      drag(label, { x: 5, y: 30 });
      fireEvent.click(label);
      await expectStored(tableKey, [CELLS[1], CELLS[0], CELLS[2]]);
      expect(onSelectionChange).toHaveBeenCalledTimes(1);
      expect(onSelectionChange).toHaveBeenLastCalledWith(CELLS[0]);
    });

    it("should select a moved column's cells", async () => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange);
      const label = c.getByText("C");
      drag(label, { x: -140, y: 5 });
      fireEvent.click(label);
      await expectStored(tableKey, [
        ["02", "00", "01"],
        ["12", "10", "11"],
        ["22", "20", "21"],
      ]);
      expect(onSelectionChange).toHaveBeenCalledTimes(1);
      expect(onSelectionChange).toHaveBeenLastCalledWith(["02", "12", "22"]);
    });

    it("should move every selected row as a block", async () => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange, [
        ...CELLS[0],
        ...CELLS[1],
      ]);
      const transform = (selector: string) =>
        c.container.querySelector<HTMLElement>(selector)?.style.transform;
      press(c.getByText("1"), { x: 5, y: 30 });
      await frame();
      expect(offsetOf(transform("[id='00']"))).toEqual({ x: 0, y: 36 });
      expect(offsetOf(transform("[id='12']"))).toEqual({ x: 0, y: 36 });
      expect(offsetOf(transform("[id='20']"))).toEqual({ x: 0, y: -72 });
      expect(
        c.container.querySelectorAll(".pluto-table-frame__move-source"),
      ).toHaveLength(2);
      release({ x: 5, y: 30 });
      await expectStored(tableKey, [CELLS[2], CELLS[0], CELLS[1]]);
      expect(onSelectionChange).toHaveBeenLastCalledWith([...CELLS[0], ...CELLS[1]]);
    });

    it("should close a gapped selection into one block", async () => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange, [
        ...CELLS[0],
        ...CELLS[2],
      ]);
      drag(c.getByText("1"), { x: 5, y: 200 });
      await expectStored(tableKey, [CELLS[1], CELLS[0], CELLS[2]]);
      expect(onSelectionChange).toHaveBeenLastCalledWith([...CELLS[0], ...CELLS[2]]);
    });

    it("should move every selected column as a block", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true, undefined, [
        ...CELLS.map((row) => row[0]),
        ...CELLS.map((row) => row[1]),
      ]);
      drag(c.getByText("A"), { x: 200, y: 5 });
      await expectStored(tableKey, [
        ["02", "00", "01"],
        ["12", "10", "11"],
        ["22", "20", "21"],
      ]);
    });

    it("should move only the pressed row when it is not selected", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, true, undefined, CELLS[1]);
      drag(c.getByText("3"), { x: 5, y: -60 });
      await expectStored(tableKey, [CELLS[2], CELLS[0], CELLS[1]]);
    });

    it.each([
      ["Escape", () => fireEvent.keyDown(window, { key: "Escape" })],
      ["a lost pointer", () => fireEvent.pointerCancel(window, at({ x: 200, y: 5 }))],
    ])("should drop a move on %s", async (_, cancel) => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange);
      press(c.getByText("A"), { x: 200, y: 5 });
      await frame();
      cancel();
      fireEvent.pointerUp(window, at({ x: 200, y: 5 }));
      expect(c.container.querySelector(".pluto-table-frame--moving")).toBeNull();
      expect(onSelectionChange).not.toHaveBeenCalled();
      await expectStored(tableKey, CELLS);
    });

    it("should blank the value cells a move displaces until it ends", async () => {
      const keys = ["a", "b", "c"];
      const band = { key: "low", threshold: 0, color: "#ff0000" };
      const redline = { bands: [band], smooth: false };
      const project = await client.projects.create({
        name: `move_values ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "move_values_table",
        rows: [
          {
            size: ROW_SIZE,
            cells: keys.map((k) => ({ key: k, config: { ...VALUE_CONFIG, redline } })),
          },
        ],
        columns: keys.map(() => ({ size: COL_SIZE })),
      });
      await loadTable(wrapper, created.key);
      const c = render(
        <Table.Suspended tableKey={created.key}>
          <Table.Table editable visible />
        </Table.Suspended>,
        { wrapper },
      );
      // The left edges of the cells and the bars the next render draws, ascending.
      const drawn = (): number[] => {
        const { calls } = recorder.upper2d.raw;
        const before = { calls: calls.length, scissors: scissors().length };
        pumpRender();
        // Each draw moves the canvas to its cell, then clips to its box in the cell.
        const places = calls.slice(before.calls).filter((c) => c.op === "setTransform");
        return scissors()
          .slice(before.scissors)
          .map((s, i) => Number(places[i].args[4]) + box.left(s.args[0] as box.Box))
          .sort((a, b) => a - b);
      };
      const edges = (i: number): number[] => {
        const left = Indicator.SIZE + i * COL_SIZE;
        return [left, left + 16];
      };
      const ALL = keys.flatMap((_, i) => edges(i));
      await waitFor(() => expect(drawn()).toEqual(ALL));
      // A lands past B, so A and B slide and C stays put.
      press(c.getByText("A"), { x: 100, y: 5 });
      await frame();
      await waitFor(() => expect(drawn()).toEqual(edges(2)));
      release({ x: 100, y: 5 });
      await waitFor(() => expect(drawn()).toEqual(ALL));
    });

    it("should blank the state of a setpoint cell that a move displaces", async () => {
      // Wide enough for a setpoint to show its state.
      const size = 160;
      const keys = ["a", "b", "c"];
      const [command, state] = await client.channels.create(
        ["command", "state"].map((name) => ({
          name: `${name}_${id.create()}`,
          dataType: "float64",
          virtual: true,
        })),
      );
      const project = await client.projects.create({
        name: `move_setpoints ${id.create()}`,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "move_setpoints_table",
        rows: [
          {
            size: ROW_SIZE,
            cells: keys.map((k) => ({
              key: k,
              config: {
                variant: "setpoint" as const,
                commandChannel: command.key,
                stateChannel: state.key,
              },
            })),
          },
        ],
        columns: keys.map(() => ({ size })),
      });
      await loadTable(wrapper, created.key);
      const c = render(
        <Table.Suspended tableKey={created.key}>
          <Table.Table editable visible />
        </Table.Suspended>,
        { wrapper },
      );
      const drawn = (): number => {
        const before = scissors().length;
        pumpRender();
        return scissors().length - before;
      };
      await waitFor(() => expect(drawn()).toBe(3));
      const to = { x: 1.5 * size, y: 5 };
      press(c.getByText("A"), to);
      await frame();
      await waitFor(() => expect(drawn()).toBe(1));
      release(to);
      await waitFor(() => expect(drawn()).toBe(3));
    });

    it("should keep a press that never travels a click", async () => {
      const tableKey = await createGrid();
      const onSelectionChange = vi.fn();
      const c = await renderGrid(tableKey, true, onSelectionChange);
      const label = c.getByText("A");
      drag(label, { x: 7, y: 5 });
      fireEvent.click(label);
      expect(onSelectionChange).toHaveBeenLastCalledWith(["00", "10", "20"]);
      expect(c.container.querySelector(".pluto-table-frame--moving")).toBeNull();
      await expectStored(tableKey, CELLS);
    });

    it("should not move anything when the table is not editable", async () => {
      const tableKey = await createGrid();
      const c = await renderGrid(tableKey, false);
      press(c.getByText("A"), { x: 200, y: 5 });
      await frame();
      expect(c.container.querySelector(".pluto-table-frame--moving")).toBeNull();
      release({ x: 200, y: 5 });
      await expectStored(tableKey, CELLS);
    });
  });

  describe("selecting cells", () => {
    const BINDINGS = {
      [Table.SELECT_ALL_COMMAND]: ["Mod+A"],
      [Table.ERASE_COMMAND]: ["Delete"],
      [Table.CLEAR_SELECTION_COMMAND]: ["Escape"],
    };

    // renderSelectable renders a table of four rows and three columns that keeps its
    // selection. The cell in column b of row 2 has the key b2.
    const renderSelectable = async (start: string[] = []) => {
      const project = await client.projects.create({ name: `select ${id.create()}` });
      const { key: tableKey } = await client.tables.create({
        project: project.key,
        name: "select_table",
        rows: [1, 2, 3, 4].map((y) => ({
          key: `r${y}`,
          size: ROW_SIZE,
          cells: ["a", "b", "c"].map((x) => ({
            key: `${x}${y}`,
            config: { variant: "text" as const, value: `cell ${x}${y}` },
          })),
        })),
        columns: ["a", "b", "c"].map((x) => ({ key: x, size: COL_SIZE })),
      });
      await loadTable(wrapper, tableKey);
      const onSelectionChange = vi.fn();
      const Stateful = (): ReactElement => {
        const [selected, setSelected] = useState(start);
        onSelectionChange.mockImplementation(setSelected);
        return (
          <>
            <button onClick={() => setSelected([])}>clear</button>
            <Table.Table
              editable
              visible
              selected={selected}
              onSelectionChange={onSelectionChange}
            />
          </>
        );
      };
      const c = render(
        <Shortcut.Provider bindings={BINDINGS} os="Linux">
          <Table.Suspended tableKey={tableKey}>
            <Stateful />
          </Table.Suspended>
        </Shortcut.Provider>,
        { wrapper },
      );
      await waitFor(() => expect(c.getByText("cell a1")).toBeTruthy());
      const press = (key: string, init: KeyboardEventInit = {}): void => {
        fireEvent.keyDown(document.activeElement ?? document.body, { key, ...init });
      };
      const expectSelected = (...cells: string[]): void =>
        expect(onSelectionChange).toHaveBeenLastCalledWith(cells);
      return { ...c, tableKey, press, expectSelected, onSelectionChange };
    };

    const SHIFT = { shiftKey: true };
    const CTRL = { ctrlKey: true };

    it("should grow and shrink the block with Shift and the arrow keys", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b2"));
      c.press("ArrowRight", SHIFT);
      c.press("ArrowDown", SHIFT);
      c.expectSelected("b2", "c2", "b3", "c3");
      c.press("ArrowLeft", SHIFT);
      c.press("ArrowLeft", SHIFT);
      c.expectSelected("a2", "b2", "a3", "b3");
    });

    // Each row takes the corners, so new ones render every row again.
    it("should not work out the lines or the corners again for a new selection", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b2"));
      const construct = vi.spyOn(Borders, "construct");
      const corners = vi.spyOn(Borders, "corners");
      c.press("ArrowDown");
      c.expectSelected("b3");
      expect(construct).not.toHaveBeenCalled();
      expect(corners).not.toHaveBeenCalled();
    });

    it("should start a new block after a click on the same cell", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a1"));
      c.press("ArrowRight", SHIFT);
      fireEvent.click(c.getByText("cell a1"));
      c.press("ArrowDown", SHIFT);
      c.expectSelected("a1", "a2");
    });

    it("should stop the block at the edge of the table", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a1"));
      c.press("ArrowRight", SHIFT);
      c.onSelectionChange.mockClear();
      c.press("ArrowUp", SHIFT);
      expect(c.onSelectionChange).not.toHaveBeenCalled();
    });

    it("should move from the anchor on an arrow key without Shift", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a1"));
      c.press("ArrowRight", SHIFT);
      c.press("ArrowRight", SHIFT);
      c.press("ArrowDown");
      c.expectSelected("a2");
    });

    it("should extend a row by whole rows", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      c.press("ArrowDown", SHIFT);
      c.expectSelected("a2", "b2", "c2", "a3", "b3", "c3");
    });

    it("should keep the anchor through several Shift clicks on row numbers", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      fireEvent.click(c.getByText("4"), SHIFT);
      fireEvent.click(c.getByText("1"), SHIFT);
      c.expectSelected("a1", "b1", "c1", "a2", "b2", "c2");
    });

    it("should select whole columns from a cell to a Shift click on a letter", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b3"));
      fireEvent.click(c.getByText("C"), SHIFT);
      c.expectSelected("b1", "c1", "b2", "c2", "b3", "c3", "b4", "c4");
    });

    it("should select every cell on Mod+A from anywhere in the tab", async () => {
      const c = await renderSelectable();
      expect(document.activeElement).toBe(document.body);
      c.press("a", { code: "KeyA", ctrlKey: true });
      expect(c.onSelectionChange.mock.lastCall?.[0]).toHaveLength(12);
      c.press("ArrowDown");
      c.expectSelected("a2");
    });

    it("should extend a selection that the caller gave", async () => {
      const c = await renderSelectable(["a2", "b2"]);
      fireEvent.click(c.getByText("cell b3"), SHIFT);
      c.expectSelected("a2", "b2", "a3", "b3");
    });

    it("should start a new block once the caller clears the selection", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a1"));
      fireEvent.click(c.getByText("clear"));
      fireEvent.click(c.getByText("cell b3"), SHIFT);
      c.expectSelected("b3");
    });

    it("should move from a selected cell after a click takes another one out", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a1"));
      fireEvent.click(c.getByText("cell c3"), CTRL);
      fireEvent.click(c.getByText("cell c3"), CTRL);
      c.press("ArrowDown");
      c.expectSelected("a2");
    });

    it("should move from the cells that are left when a selected row goes away", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      fireEvent.click(c.getByText("3"), SHIFT);
      await act(async () => {
        await client.tables.dispatch(c.tableKey, table.removeRow({ key: "r2" }));
      });
      await waitFor(() => expect(c.queryByText("cell a2")).toBeNull());
      c.press("ArrowDown");
      c.expectSelected("a4");
    });

    it.each([
      ["a row", "2", "a3"],
      ["the last row", "4", "a3"],
      ["a column", "B", "c1"],
      ["the last column", "C", "b1"],
    ])(
      "should go on from the place of %s that Delete removes",
      async (_, name, cell) => {
        const c = await renderSelectable();
        fireEvent.click(c.getByText(name));
        c.press("Delete", { code: "Delete" });
        c.press("ArrowDown");
        c.expectSelected(cell);
      },
    );

    it("should remove one row when Delete is pressed twice", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      c.press("Delete", { code: "Delete" });
      await waitFor(() => expect(c.queryByText("cell a2")).toBeNull());
      c.press("Delete", { code: "Delete" });
      await act(async () => {});
      expect(c.queryByText("cell a3")).not.toBeNull();
    });

    it("should go on from the place of a row that another person removes", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b2"));
      await act(async () => {
        await client.tables.dispatch(c.tableKey, table.removeRow({ key: "r2" }));
      });
      await waitFor(() => expect(c.queryByText("cell b2")).toBeNull());
      c.press("ArrowUp");
      c.expectSelected("b3");
      c.press("ArrowUp");
      c.expectSelected("b1");
    });

    it("should go on from the place that a row moved to before Delete", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      await act(async () => {
        await client.tables.dispatch(c.tableKey, table.moveRow({ key: "r2", to: 2 }));
      });
      c.press("Delete", { code: "Delete" });
      await waitFor(() => expect(c.queryByText("cell a2")).toBeNull());
      c.press("ArrowDown");
      c.expectSelected("a4");
    });

    it("should go on from the place of cells that the caller selected", async () => {
      const c = await renderSelectable(["a2", "b2", "c2"]);
      fireEvent.contextMenu(c.getByText("cell a2"));
      c.press("Delete", { code: "Delete" });
      await waitFor(() => expect(c.queryByText("cell a2")).toBeNull());
      c.press("ArrowDown");
      c.expectSelected("a3");
    });

    it("should select nothing on an arrow key once cleared cells are removed", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b2"));
      fireEvent.click(c.getByText("clear"));
      await act(async () => {
        await client.tables.dispatch(c.tableKey, table.removeRow({ key: "r2" }));
      });
      await waitFor(() => expect(c.queryByText("cell b2")).toBeNull());
      c.press("ArrowDown");
      c.expectSelected("b2");
    });

    it("should follow the place of a removed row as others change the table", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell a2"));
      const remove = async (row: number): Promise<void> => {
        await act(async () => {
          await client.tables.dispatch(c.tableKey, table.removeRow({ key: `r${row}` }));
        });
        await waitFor(() => expect(c.queryByText(`cell a${row}`)).toBeNull());
      };
      await remove(2);
      await remove(1);
      c.press("ArrowDown");
      c.expectSelected("a3");
      await remove(3);
      c.press("ArrowDown");
      c.expectSelected("a4");
    });

    it("should clear the cells and their place on Escape after Delete", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("2"));
      c.press("Delete", { code: "Delete" });
      await waitFor(() => expect(c.queryByText("cell a2")).toBeNull());
      c.press("Escape", { code: "Escape" });
      c.expectSelected();
      c.press("ArrowDown");
      c.expectSelected();
    });

    it("should select nothing on an arrow key once Escape clears the cells", async () => {
      const c = await renderSelectable();
      fireEvent.click(c.getByText("cell b2"));
      c.press("Escape", { code: "Escape" });
      c.expectSelected();
      c.press("ArrowDown");
      c.expectSelected();
    });

    it("should light the corner only while every cell is selected", async () => {
      const c = await renderSelectable();
      const corner = c.container.querySelector(".pluto-table__select-all");
      assertDefined(corner);
      fireEvent.click(corner);
      expect(corner.classList.contains("lyra--selected")).toBe(true);
      fireEvent.click(c.getByText("cell a1"), { ctrlKey: true });
      expect(corner.classList.contains("lyra--selected")).toBe(false);
    });
  });

  describe("resizing rows and columns", () => {
    const at = (p: number) => ({
      pointerId: 1,
      button: 0,
      isPrimary: true,
      clientX: p,
      clientY: p,
    });

    const press = async (handle: HTMLElement, by: number): Promise<void> => {
      fireEvent.pointerDown(handle, at(300));
      fireEvent.pointerMove(window, at(300 + by));
      await act(scheduler.nextFrame);
    };

    const drag = async (handle: HTMLElement, by: number): Promise<void> => {
      await press(handle, by);
      fireEvent.pointerUp(window, at(300 + by));
    };

    const renderSizes = async (selected: string[]) => {
      const project = await client.projects.create({ name: `resize ${id.create()}` });
      const { key: tableKey } = await client.tables.create({
        project: project.key,
        name: "resize_table",
        rows: [40, 60, 80].map((size, y) => ({
          key: `r${y}`,
          size,
          cells: ["a", "b", "c"].map((x) => ({
            key: `${x}${y}`,
            config: { variant: "text" as const, value: `cell ${x}${y}` },
          })),
        })),
        columns: [100, 200, 50].map((size, x) => ({ key: `c${x}`, size })),
      });
      await loadTable(wrapper, tableKey);
      const c = render(
        <Table.Suspended tableKey={tableKey}>
          <Table.Table editable visible selected={selected} />
        </Table.Suspended>,
        { wrapper },
      );
      await waitFor(() => expect(c.getByText("cell a0")).toBeTruthy());
      const expectSizes = async (columns: number[], rows: number[]): Promise<void> =>
        await waitFor(async () => {
          const stored = await client.tables.retrieve({ key: tableKey });
          expect(stored.columns.map(({ size }) => size)).toEqual(columns);
          expect(stored.rows.map(({ size }) => size)).toEqual(rows);
        });
      const width = (): string | undefined =>
        c.container.querySelector<HTMLElement>(".pluto-table")?.style.width;
      return { ...c, tableKey, expectSizes, width };
    };

    const A_AND_B = ["a0", "a1", "a2", "b0", "b1", "b2"];
    const ROWS_1_AND_2 = ["a0", "b0", "c0", "a1", "b1", "c1"];

    it.each(["A", "B"])(
      "should grow the selected columns together by the drag of column %s",
      async (column) => {
        const c = await renderSizes(A_AND_B);
        await drag(c.getByLabelText(`Resize column ${column}`), 60);
        await c.expectSizes([120, 240, 50], [40, 60, 80]);
      },
    );

    it("should grow the selected rows together by the drag", async () => {
      const c = await renderSizes(ROWS_1_AND_2);
      await drag(c.getByLabelText("Resize row 2"), 50);
      await c.expectSizes([100, 200, 50], [60, 90, 80]);
    });

    it.each([
      ["column B", ["b0", "b1", "b2"]],
      ["row 2", ["a1", "b1", "c1"]],
    ])(
      "should render only the cells of %s while a drag resizes it",
      async (name, of) => {
        const content = vi.spyOn(Cell.REGISTRY.text, "Content");
        const c = await renderSizes([]);
        const handle = c.getByLabelText(`Resize ${name}`);
        await press(handle, 20);
        content.mockClear();
        fireEvent.pointerMove(window, at(321));
        await act(scheduler.nextFrame);
        const rendered = content.mock.calls.map(([{ cellKey }]) => cellKey);
        expect(new Set(rendered)).toEqual(new Set(of));
      },
    );

    it("should stop the group when its smallest column reaches the floor", async () => {
      const c = await renderSizes(A_AND_B);
      await drag(c.getByLabelText("Resize column B"), -290);
      await c.expectSizes([32, 64, 50], [40, 60, 80]);
    });

    it("should resize one column alone when it is not selected", async () => {
      const c = await renderSizes(A_AND_B);
      await drag(c.getByLabelText("Resize column C"), 30);
      await c.expectSizes([100, 200, 80], [40, 60, 80]);
    });

    it("should send one resize, on the release, however long the drag takes", async () => {
      const c = await renderSizes(A_AND_B);
      const send = spyOnSend(client);
      await press(c.getByLabelText("Resize column A"), 20);
      fireEvent.pointerMove(window, at(360));
      await act(scheduler.nextFrame);
      expect(dispatchesTo(send, "/table/dispatch", c.tableKey)).toHaveLength(0);
      fireEvent.pointerUp(window, at(360));
      await c.expectSizes([120, 240, 50], [40, 60, 80]);
      expect(dispatchesTo(send, "/table/dispatch", c.tableKey)).toHaveLength(1);
    });

    it.each([
      ["Escape", () => fireEvent.keyDown(window, { key: "Escape" })],
      ["a lost pointer", () => fireEvent.pointerCancel(window, at(350))],
    ])("should go back on %s and leave nothing to undo", async (_, cancel) => {
      const c = await renderSizes(A_AND_B);
      const before = c.width();
      await press(c.getByLabelText("Resize column A"), 50);
      await waitFor(() => expect(c.width()).not.toBe(before));
      cancel();
      fireEvent.pointerUp(window, at(350));
      await waitFor(() => expect(c.width()).toBe(before));
      expect(client.tables.hasUndo(c.tableKey)).toBe(false);
      // A later resize reaches the Core, so an earlier one would have too.
      await drag(c.getByLabelText("Resize row 1"), 10);
      await c.expectSizes([100, 200, 50], [50, 60, 80]);
    });

    describe("while another person changes the table", () => {
      const renderShared = async () => {
        const c = await renderSizes(A_AND_B);
        const remote = createTestClient();
        await remote.tables.retrieve({ key: c.tableKey });
        await press(c.getByLabelText("Resize column A"), 60);
        await waitFor(() => expect(c.width()).toBe("410px"));
        const edit = async (action: table.Action): Promise<boolean> =>
          await remote.tables.dispatch(c.tableKey, action);
        return { ...c, edit };
      };

      it("should keep the dragged size over theirs, and go back to theirs on Escape", async () => {
        const c = await renderShared();
        await c.edit(table.resizeCol({ key: "c0", size: 300 }));
        await c.edit(table.resizeCol({ key: "c2", size: 90 }));
        await waitFor(() => expect(c.width()).toBe("450px"));
        fireEvent.keyDown(window, { key: "Escape" });
        await waitFor(() => expect(c.width()).toBe("590px"));
        fireEvent.pointerUp(window, at(350));
        await c.expectSizes([300, 200, 90], [40, 60, 80]);
      });

      it("should end the drag and send nothing when they delete the column", async () => {
        const c = await renderShared();
        const send = spyOnSend(client);
        await c.edit(table.removeCol({ key: "c0" }));
        await waitFor(() => expect(c.width()).toBe("250px"));
        fireEvent.pointerUp(window, at(350));
        await c.expectSizes([200, 50], [40, 60, 80]);
        expect(dispatchesTo(send, "/table/dispatch", c.tableKey)).toHaveLength(0);
      });
    });

    it("should resize one column alone when only some of its cells are selected", async () => {
      const c = await renderSizes(["a0", "b0"]);
      await drag(c.getByLabelText("Resize column A"), 30);
      await c.expectSizes([130, 200, 50], [40, 60, 80]);
    });
  });

  describe("sparse cell configs", () => {
    // A value cell stored with only its variant takes every other field from the
    // schema defaults, so it renders instead of crashing on missing fields.
    it("renders a value cell carrying only its variant", async () => {
      const project = await client.projects.create({ name: `sparse ${id.create()}` });
      const created = await client.tables.create({
        project: project.key,
        name: "sparse_table",
        rows: [
          { size: ROW_SIZE, cells: [{ key: "a", config: { variant: "readout" } }] },
        ],
        columns: [{ size: COL_SIZE }],
      });
      await loadTable(wrapper, created.key);
      const Wrapped = (): ReactElement => (
        <Table.Suspended tableKey={created.key}>
          <Table.Table visible />
        </Table.Suspended>
      );
      const { container } = render(<Wrapped />, { wrapper });
      await waitFor(() => {
        expect(container.querySelector(".pluto-table-frame")).not.toBeNull();
        expect(container.querySelector(".pluto-table__cell--readout")).not.toBeNull();
      });
    });
  });
});
