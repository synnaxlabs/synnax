// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight, renderThemed } from "@synnaxlabs/lyra/styletest";
import { id, uuid } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, Suspense } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Channel } from "@/channel";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { telemTest } from "@/telem/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const DRAG_HANDLE = "Drag channel";

const DRAG = { dataTransfer: new DataTransfer() };

const DragSource = ({ channels }: { channels: channel.Key[] }): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <button
      onDragStart={(event) =>
        startDrag({ event, items: channels.map(Channel.createHaulItem), preview: null })
      }
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};

const UNDO = "Undo";

const UndoButton = (): ReactElement => {
  const { undo } = Table.useUndo();
  return <button onClick={() => undo()}>{UNDO}</button>;
};

const READOUT = table.readoutCellConfigZ.parse({ variant: "readout" });
const TEXT = table.textCellConfigZ.parse({ variant: "text", value: "label" });

describe("Table", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...aetherTable.REGISTRY,
        ...value.REGISTRY,
        ...setpoint.REGISTRY,
        ...button.REGISTRY,
        ...stateIndicator.REGISTRY,
      },
      renderContext: canvasTest.record(),
      telemFactories: [new telemTest.TestFactory()],
    });
    wrapper = ({ children }) => (
      <Synnax>
        <Haul.Provider>{children}</Haul.Provider>
      </Synnax>
    );
  });

  describe("channel drop", () => {
    const LABELED: table.Row[] = [
      {
        key: "r0",
        size: 40,
        cells: [
          { key: "label", config: TEXT, borders: {} },
          { key: "readout", config: READOUT, borders: {} },
        ],
      },
    ];

    interface RenderParams {
      editable?: boolean;
      rows?: table.Row[];
      columns?: number;
      channelCount?: number;
    }

    const renderTable = async ({
      editable = true,
      rows = LABELED,
      columns = 2,
      channelCount = 1,
    }: RenderParams = {}) => {
      const project = await client.projects.create({ name: `table_${uuid.create()}` });
      const channels = await Promise.all(
        Array.from({ length: channelCount }, async () => {
          const ch = await client.channels.create({
            name: id.create(),
            dataType: DataType.FLOAT32,
            virtual: true,
          });
          return ch.key;
        }),
      );
      const created = await client.tables.create({
        project: project.key,
        name: "drop",
        rows,
        columns: Array.from({ length: columns }, () => ({ size: 100 })),
      });
      const onSelectionChange = vi.fn();
      const Wrapper = wrapper;
      const { container } = await renderThemed(
        <Wrapper>
          <Suspense>
            <DragSource channels={channels} />
            <Table.Suspended tableKey={created.key}>
              <UndoButton />
              <Table.Table
                editable={editable}
                visible
                onSelectionChange={onSelectionChange}
              />
            </Table.Suspended>
          </Suspense>
        </Wrapper>,
      );
      const surface = await waitFor(() => {
        const el = container.querySelector(".pluto-table-surface");
        if (el == null) throw new Error("table surface did not render");
        return el;
      });
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE), DRAG);
      const cell = (cellKey: string): Element => {
        const el = container.querySelector(`#${cellKey}`);
        if (el == null) throw new Error(`cell ${cellKey} did not render`);
        return el;
      };
      const configs = async () =>
        (await client.tables.retrieve(created.key)).rows.map((r) =>
          r.cells.map((c) => c.config),
        );
      const first = rows[0]?.cells[0]?.key;
      if (first != null) await waitFor(() => cell(first));
      return {
        key: created.key,
        channels,
        surface,
        container,
        cell,
        configs,
        onSelectionChange,
      };
    };

    const BLANK = table.textCellConfigZ.parse({ variant: "text" });

    const placeholders = (container: Element) => ({
      row: container.querySelector(".pluto-table-frame__drop-row") as HTMLElement,
      col: container.querySelector(".pluto-table-frame__drop-col") as HTMLElement,
    });

    it("should lightly highlight the cells and the placeholders during a channel drag", async () => {
      const { surface, cell, container } = await renderTable();
      await waitFor(() => expect(dropHighlight(cell("label"))).toBe("light"));
      expect(dropHighlight(cell("readout"))).toBe("light");
      const { row, col } = placeholders(container);
      expect(dropHighlight(row)).toBe("light");
      expect(dropHighlight(col)).toBe("light");
      expect(dropHighlight(surface)).toBe("none");
    });

    it("should place the placeholders under and right of the table without moving it", async () => {
      const { container } = await renderTable();
      const { row, col } = placeholders(container);
      expect(row.style.width).toBe("200px");
      expect(row.style.height).toBe("40px");
      expect(col.style.width).toBe("100px");
      expect(col.style.height).toBe("40px");
      expect(getComputedStyle(row).position).toBe("absolute");
      expect(getComputedStyle(col).position).toBe("absolute");
      for (const control of ["add-row", "add-col"]) {
        const el = container.querySelector(`.pluto-table-frame__${control}`) as Element;
        expect(getComputedStyle(el).visibility).toBe("hidden");
      }
    });

    it("should strongly highlight only the cell under a channel drag", async () => {
      const { surface, cell, container } = await renderTable();
      fireEvent.dragEnter(cell("label"), DRAG);
      await waitFor(() => expect(dropHighlight(cell("label"))).toBe("strong"));
      expect(dropHighlight(cell("readout"))).toBe("light");
      expect(dropHighlight(placeholders(container).row)).toBe("light");
      expect(dropHighlight(surface)).toBe("none");
      fireEvent.dragEnter(cell("readout"), DRAG);
      await waitFor(() => expect(dropHighlight(cell("readout"))).toBe("strong"));
      expect(dropHighlight(cell("label"))).toBe("light");
    });

    it("should strongly highlight the placeholder row during a channel drag below the table", async () => {
      const { surface, container } = await renderTable();
      fireEvent.dragEnter(surface, DRAG);
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).row)).toBe("strong"),
      );
      expect(dropHighlight(placeholders(container).col)).toBe("light");
      expect(dropHighlight(surface)).toBe("none");
    });

    // at returns drag event init at an offset from the table's bottom right corner.
    const at = (container: Element, right: number, below: number) => {
      const b = (container.querySelector("table") as Element).getBoundingClientRect();
      return { ...DRAG, clientX: b.right + right, clientY: b.bottom + below };
    };

    it("should strongly highlight the placeholder column during a channel drag right of the table", async () => {
      const { surface, container } = await renderTable();
      fireEvent.dragEnter(surface, DRAG);
      fireEvent.dragOver(surface, at(container, 60, -10));
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).col)).toBe("strong"),
      );
      expect(dropHighlight(placeholders(container).row)).toBe("light");
    });

    it("should pick the placeholder row when a drag is further below the table than right of it", async () => {
      const { surface, container } = await renderTable();
      fireEvent.dragEnter(surface, DRAG);
      fireEvent.dragOver(surface, at(container, 20, 60));
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).row)).toBe("strong"),
      );
      expect(dropHighlight(placeholders(container).col)).toBe("light");
    });

    it("should remove the placeholders when the drag ends", async () => {
      const { container } = await renderTable();
      expect(placeholders(container).row).not.toBeNull();
      fireEvent.dragEnd(screen.getByText(DRAG_HANDLE), DRAG);
      await waitFor(() => expect(placeholders(container).row).toBeNull());
      expect(placeholders(container).col).toBeNull();
    });

    it("should add a column bound to a channel dropped right of the table", async () => {
      const { key, channels, surface, container, configs } = await renderTable();
      fireEvent.drop(surface, at(container, 60, -10));
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [TEXT, READOUT, { ...READOUT, channel: channels[0] }],
        ]),
      );
      const t = await client.tables.retrieve(key);
      expect(t.columns.map((c) => c.size)).toEqual([100, 100, 100]);
    });

    it("should add rows for the channels dropped right of the table past its last row", async () => {
      const { key, channels, surface, container, configs } = await renderTable({
        channelCount: 3,
      });
      fireEvent.drop(surface, at(container, 60, -10));
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [TEXT, READOUT, { ...READOUT, channel: channels[0] }],
          [BLANK, BLANK, { ...READOUT, channel: channels[1] }],
          [BLANK, BLANK, { ...READOUT, channel: channels[2] }],
        ]),
      );
      expect((await client.tables.retrieve(key)).rows.map((r) => r.size)).toEqual([
        40, 40, 40,
      ]);
    });

    it("should fill every column of a table with no rows for a drop right of it", async () => {
      const { channels, surface, container, configs } = await renderTable({
        rows: [],
        columns: 2,
      });
      fireEvent.drop(surface, at(container, 60, -10));
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [BLANK, BLANK, { ...READOUT, channel: channels[0] }],
        ]),
      );
    });

    it("should make a one-cell column in an empty table", async () => {
      const { channels, surface, container, configs } = await renderTable({
        rows: [],
        columns: 0,
      });
      fireEvent.drop(surface, at(container, 60, -10));
      await waitFor(async () =>
        expect(await configs()).toEqual([[{ ...READOUT, channel: channels[0] }]]),
      );
    });

    it("should not highlight a table that is not editable", async () => {
      const { surface, cell, container } = await renderTable({ editable: false });
      fireEvent.dragEnter(cell("readout"), DRAG);
      await expectAlways(() => expect(dropHighlight(cell("readout"))).toBe("none"));
      expect(dropHighlight(surface)).toBe("none");
      expect(container.querySelector(".pluto-table-frame__drop-row")).toBeNull();
    });

    it("should bind a readout to a channel dropped on it", async () => {
      const { channels, cell, configs } = await renderTable();
      fireEvent.drop(cell("readout"), DRAG);
      await waitFor(async () =>
        expect(await configs()).toEqual([[TEXT, { ...READOUT, channel: channels[0] }]]),
      );
    });

    it("should add a row bound to a channel dropped outside a cell", async () => {
      const { key, channels, surface, configs } = await renderTable();
      fireEvent.drop(surface, DRAG);
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [TEXT, READOUT],
          [BLANK, { ...READOUT, channel: channels[0] }],
        ]),
      );
      expect((await client.tables.retrieve(key)).rows[1].size).toBe(40);
    });

    describe("format", () => {
      const RED = { type: "fixed", value: [255, 0, 0, 255] } as const;
      const LINE = table.lineZ.parse({ width: 2 });
      const ROWS: table.Row[] = ["a", "b"].map((key) =>
        table.rowZ.parse({
          key,
          size: 40,
          cells: [
            {
              key: `${key}0`,
              config: TEXT,
              fillColor: RED,
              borders: { bottom: LINE, right: LINE },
            },
          ],
        }),
      );

      it("should keep the fill and the lines of a text cell that takes a channel", async () => {
        const { key, cell } = await renderTable({ rows: ROWS, columns: 1 });
        fireEvent.drop(cell("b0"), DRAG);
        await waitFor(async () => {
          const [dropped] = (await client.tables.retrieve(key)).rows[1].cells;
          expect(dropped.config.variant).toBe("readout");
          expect(dropped.fillColor).toEqual(RED);
          expect(dropped.borders).toMatchObject({ bottom: LINE, right: LINE });
        });
      });

      it("should give a new row the fill of the last one and move the outer line to it", async () => {
        const { key, surface } = await renderTable({ rows: ROWS, columns: 1 });
        fireEvent.drop(surface, DRAG);
        await waitFor(async () => {
          const { rows } = await client.tables.retrieve(key);
          expect(rows).toHaveLength(3);
          expect(rows[1].cells[0].borders.bottom).toBeUndefined();
          expect(rows[2].cells[0].fillColor).toEqual(RED);
          expect(rows[2].cells[0].borders).toMatchObject({ bottom: LINE, right: LINE });
        });
      });
    });

    it("should turn a text cell into a readout bound to a channel dropped on it", async () => {
      const { key, channels, cell, configs } = await renderTable();
      fireEvent.drop(cell("label"), DRAG);
      await waitFor(async () =>
        expect((await configs())[0][0]).toMatchObject({
          ...READOUT,
          channel: channels[0],
        }),
      );
      const t = await client.tables.retrieve(key);
      expect(t.rows).toHaveLength(1);
      expect(t.rows[0].size).toBe(40);
      expect(t.rows[0].cells.map((c) => c.key)).toEqual(["label", "readout"]);
      expect(t.columns.map((c) => c.size)).toEqual([100, 100]);
      expect(t.rows[0].cells[1].config).toEqual(READOUT);
    });

    it("should bind the first of several channels and add a row for each other", async () => {
      const { channels, cell, configs } = await renderTable({ channelCount: 3 });
      fireEvent.drop(cell("readout"), DRAG);
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [TEXT, { ...READOUT, channel: channels[0] }],
          [BLANK, { ...READOUT, channel: channels[1] }],
          [BLANK, { ...READOUT, channel: channels[2] }],
        ]),
      );
    });

    it("should bind the first of several channels to a text cell and add rows for the rest", async () => {
      const { channels, cell, configs } = await renderTable({ channelCount: 2 });
      fireEvent.drop(cell("label"), DRAG);
      await waitFor(async () => {
        const got = await configs();
        expect(got).toHaveLength(2);
        expect(got[0][0]).toMatchObject({ ...READOUT, channel: channels[0] });
        expect(got[1]).toEqual([{ ...READOUT, channel: channels[1] }, BLANK]);
      });
    });

    it("should add the rows for the other channels in the column of the bound cell", async () => {
      const { channels, cell, configs } = await renderTable({
        rows: [
          {
            key: "r0",
            size: 40,
            cells: [
              { key: "a", config: TEXT, borders: {} },
              { key: "b", config: TEXT, borders: {} },
            ],
          },
        ],
        channelCount: 3,
      });
      fireEvent.drop(cell("b"), DRAG);
      await waitFor(async () => {
        const got = await configs();
        expect(got).toHaveLength(3);
        expect(got[0][1]).toMatchObject({ ...READOUT, channel: channels[0] });
        expect(got.slice(1)).toEqual([
          [BLANK, { ...READOUT, channel: channels[1] }],
          [BLANK, { ...READOUT, channel: channels[2] }],
        ]);
      });
    });

    it("should put the readout in the first column when the last row has none", async () => {
      const { channels, surface, configs } = await renderTable({
        rows: [
          {
            key: "r0",
            size: 40,
            cells: [
              { key: "a", config: TEXT, borders: {} },
              { key: "b", config: TEXT, borders: {} },
            ],
          },
        ],
      });
      fireEvent.drop(surface, DRAG);
      await waitFor(async () =>
        expect(await configs()).toEqual([
          [TEXT, TEXT],
          [{ ...READOUT, channel: channels[0] }, BLANK],
        ]),
      );
    });

    it("should make a one-cell row in an empty table", async () => {
      const { channels, surface, configs } = await renderTable({
        rows: [],
        columns: 0,
      });
      fireEvent.drop(surface, DRAG);
      await waitFor(async () =>
        expect(await configs()).toEqual([[{ ...READOUT, channel: channels[0] }]]),
      );
    });

    const rowOf = (config: table.CellConfig): table.Row[] => [
      { key: "r0", size: 40, cells: [{ key: "control", config, borders: {} }] },
    ];

    it.each(["switch", "setpoint", "select"] as const)(
      "should set the state channel and not the command channel of a %s",
      async (variant) => {
        const config = table.cellConfigZ.parse({ variant });
        const { channels, cell, configs } = await renderTable({
          rows: rowOf(config),
          columns: 1,
          channelCount: 2,
        });
        await waitFor(() => expect(dropHighlight(cell("control"))).toBe("light"));
        fireEvent.dragEnter(cell("control"), DRAG);
        await waitFor(() => expect(dropHighlight(cell("control"))).toBe("strong"));
        fireEvent.drop(cell("control"), DRAG);
        await waitFor(async () =>
          expect(await configs()).toEqual([
            [{ ...config, stateChannel: channels[0] }],
            [{ ...READOUT, channel: channels[1] }],
          ]),
        );
      },
    );

    it("should not highlight or change a button", async () => {
      const config = table.cellConfigZ.parse({ variant: "button" });
      const { surface, cell, configs, container, onSelectionChange } =
        await renderTable({ rows: rowOf(config), columns: 1, channelCount: 2 });
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).row)).toBe("light"),
      );
      fireEvent.dragEnter(surface, DRAG);
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).row)).toBe("strong"),
      );
      fireEvent.dragEnter(cell("control"), DRAG);
      await waitFor(() =>
        expect(dropHighlight(placeholders(container).row)).toBe("light"),
      );
      expect(dropHighlight(cell("control"))).toBe("none");
      fireEvent.drop(cell("control"), DRAG);
      await expectAlways(async () => expect(await configs()).toEqual([[config]]));
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should select and focus the cells that a drop binds", async () => {
      const { cell, onSelectionChange } = await renderTable({ channelCount: 2 });
      fireEvent.drop(cell("readout"), DRAG);
      await waitFor(() => expect(onSelectionChange).toHaveBeenCalledTimes(1));
      const [selected] = onSelectionChange.mock.calls[0] as [string[]];
      expect(selected).toHaveLength(2);
      expect(selected[0]).toBe("readout");
      expect(document.activeElement).toBe(cell("readout").closest("table"));
    });

    it("should undo a drop of several channels in one step", async () => {
      const { cell, configs } = await renderTable({ channelCount: 2 });
      fireEvent.drop(cell("readout"), DRAG);
      await waitFor(async () => expect(await configs()).toHaveLength(2));
      fireEvent.click(screen.getByText(UNDO));
      await waitFor(async () => expect(await configs()).toEqual([[TEXT, READOUT]]));
    });

    it("should not change a table that is not editable", async () => {
      const { cell, configs } = await renderTable({ editable: false });
      fireEvent.drop(cell("readout"), DRAG);
      await expectAlways(async () =>
        expect(await configs()).toEqual([[TEXT, READOUT]]),
      );
    });
  });
});
