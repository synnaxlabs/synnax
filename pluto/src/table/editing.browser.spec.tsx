// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { box, id } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import { type ReactElement, Suspense, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const BINDINGS = {
  [Table.BOLD_COMMAND]: ["Mod+B"],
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

/** Starts a drag of a cell type, as an item of a list does. */
const Source = (): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "Spec" });
  return (
    <div
      className="source"
      draggable
      onDragStart={(event) =>
        startDrag({ event, items: [Table.Cell.createHaulItem("readout")], preview: "" })
      }
      onDragEnd={onDragEnd}
    />
  );
};

const get = (selector: string): Element => {
  const el = document.querySelector(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};
const cellOf = (key: string): Element => get(`#${key}`);

interface SetupOptions extends Partial<Table.TableProps> {
  start?: string[];
}

// Three rows of text, two of readouts in the last column: a1 b1, a2 b2, a3 b3.
const setup = async ({ start = [], ...props }: SetupOptions = {}) => {
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "editing",
    rows: [1, 2, 3].map((row) => ({
      key: `r${row}`,
      size: 40,
      cells: [
        { key: `a${row}`, config: { variant: "text", value: `text ${row}` } },
        { key: `b${row}`, config: { variant: "readout", units: `u${row}` } },
      ],
    })),
    columns: [{ size: 100 }, { size: 100 }],
  });
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: { ...aetherTable.REGISTRY, ...value.REGISTRY },
    telemFactories: [],
    renderContext: canvasTest.record(),
  });
  const onSelectionChange = vi.fn<(cells: string[]) => void>();
  const onChangeVariant = vi.fn();
  const Editor = (): ReactElement => {
    const [selected, setSelected] = useState(start);
    return (
      <Table.Table
        visible
        editable
        menu={MENU}
        selected={selected}
        onSelectionChange={(cells) => {
          onSelectionChange(cells);
          setSelected(cells);
        }}
        onChangeVariant={onChangeVariant}
        {...props}
      />
    );
  };
  await renderThemed(
    <Synnax>
      <Shortcut.Provider bindings={BINDINGS} os="Windows">
        <Haul.Provider>
          <Suspense>
            <Source />
            <div style={{ width: 600, height: 400 }}>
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
  const stored = async (cell: string): Promise<table.Cell> => {
    const t = await client.tables.retrieve({ key });
    const found = t.rows.flatMap(({ cells }) => cells).find((c) => c.key === cell);
    assertDefined(found, `${cell} is not in the table`);
    return found;
  };
  return { key, onSelectionChange, onChangeVariant, stored };
};

const openMenu = async (cell: string) =>
  await userEvent.click(cellOf(cell), { button: "right" });
const choose = async (name: string) =>
  await userEvent.click(page.getByRole("menuitem", { name }));

describe("Table editing", () => {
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
  });

  describe("keys", () => {
    const weights = async (stored: (cell: string) => Promise<table.Cell>) =>
      await Promise.all(
        ["a1", "a2"].map(async (key) => {
          const { config } = await stored(key);
          return config.variant === "text" ? config.weight : null;
        }),
      );

    it("should make text bold, and regular once all of it is bold", async () => {
      const { stored } = await setup();
      await clickInPage(cellOf("a1"));
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, 400]);
      fireEvent.click(cellOf("a2"), { shiftKey: true });
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, 600]);
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([400, 400]);
    });

    it("should leave a readout as it is", async () => {
      const { stored } = await setup();
      const before = await stored("b1");
      await clickInPage(cellOf("b1"));
      await userEvent.keyboard("{Control>}b{/Control}");
      fireEvent.click(cellOf("a1"), { shiftKey: true });
      await userEvent.keyboard("{Control>}b{/Control}");
      await expect.poll(async () => await weights(stored)).toEqual([600, 400]);
      expect(await stored("b1")).toEqual(before);
    });
  });

  describe("a drag of a cell type", () => {
    const start = () =>
      fireEvent.dragStart(get(".source"), { dataTransfer: new DataTransfer() });
    const overlay = (): Element | null => document.querySelector(".pluto-table-drop");
    const targets = (): Element[] => [
      ...document.querySelectorAll(".pluto-table-drop__target"),
    ];
    const over = (cell: string) => {
      const at = box.center(box.construct(cellOf(cell)));
      fireEvent.dragEnter(cellOf(cell));
      fireDragEvent(cellOf(cell), "dragOver", at);
      return at;
    };

    it("should light the cells while it can land, and the one under it more", async () => {
      await setup();
      expect(overlay()).toBeNull();
      start();
      await expect.poll(overlay).not.toBeNull();
      expect(targets()).toHaveLength(0);
      expect(computed(get(".pluto-table-drop"), "background-color")).toBe(
        resolve("var(--haul-background)"),
      );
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
      start();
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
      start();
      over("a1");
      await expect.poll(targets).toHaveLength(2);
    });

    it("should change the cell that it lands on and select it", async () => {
      const { onChangeVariant, onSelectionChange } = await setup({ start: ["a1"] });
      start();
      fireDragEvent(cellOf("a3"), "drop", over("a3"));
      expect(onChangeVariant).toHaveBeenCalledExactlyOnceWith(["a3"], "readout");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a3"]);
      expect(document.activeElement).toBe(get(".pluto-table"));
      await expect.poll(overlay).toBeNull();
    });

    it("should change the whole selection when it lands on a part of it", async () => {
      const selected = ["a1", "a2"];
      const { onChangeVariant } = await setup({ start: selected });
      start();
      fireDragEvent(cellOf("a2"), "drop", over("a2"));
      expect(onChangeVariant).toHaveBeenCalledExactlyOnceWith(selected, "readout");
    });

    it.each([
      ["in view mode", { editable: false }],
      ["without a handler", { onChangeVariant: undefined }],
    ])("should not land %s", async (_, props) => {
      const { onChangeVariant } = await setup(props);
      start();
      fireDragEvent(cellOf("a2"), "drop", over("a2"));
      expect(overlay()).toBeNull();
      expect(onChangeVariant).not.toHaveBeenCalled();
    });
  });
});
