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
import { beforeEach, describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { telemTest } from "@/telem/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const DRAG_HANDLE = "Drag channel";

const DRAG = { dataTransfer: new DataTransfer() };

const DragSource = ({ channelKey }: { channelKey: channel.Key }): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <button
      onDragStart={(event) =>
        startDrag({ event, items: [Channel.createHaulItem(channelKey)], preview: null })
      }
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};

const VALUE = table.valueCellConfigZ.parse({ variant: "value" });
const TEXT = table.textCellConfigZ.parse({ variant: "text", value: "label" });

describe("Table", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { ...aetherTable.REGISTRY, ...value.REGISTRY },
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
    const renderTable = async (editable: boolean) => {
      const project = await client.projects.create({ name: `table_${uuid.create()}` });
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const created = await client.tables.create({
        project: project.key,
        name: "drop",
        rows: [
          {
            key: "r0",
            size: 40,
            cells: [
              { key: "label", config: TEXT },
              { key: "value", config: VALUE },
            ],
          },
        ],
        columns: [{ size: 100 }, { size: 100 }],
      });
      const Wrapper = wrapper;
      const { container } = await renderThemed(
        <Wrapper>
          <Suspense>
            <DragSource channelKey={ch.key} />
            <Table.Suspended tableKey={created.key}>
              <Table.Table editable={editable} visible />
            </Table.Suspended>
          </Suspense>
        </Wrapper>,
      );
      await waitFor(() => expect(container.querySelector("#value")).not.toBeNull());
      const surface = container.querySelector(".pluto-table-surface");
      if (surface == null) throw new Error("table surface did not render");
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE), DRAG);
      const cell = (cellKey: string): Element => {
        const el = container.querySelector(`#${cellKey}`);
        if (el == null) throw new Error(`cell ${cellKey} did not render`);
        return el;
      };
      return { key: created.key, channel: ch.key, surface, cell };
    };

    it("should highlight the table during a channel drag and strongly under it", async () => {
      const { surface } = await renderTable(true);
      expect(dropHighlight(surface)).toBe("light");
      fireEvent.dragEnter(surface, DRAG);
      expect(dropHighlight(surface)).toBe("strong");
    });

    it("should not highlight a table that is not editable", async () => {
      const { surface } = await renderTable(false);
      fireEvent.dragEnter(surface, DRAG);
      expect(dropHighlight(surface)).toBe("none");
    });

    it("should bind a value cell to a channel dropped on it", async () => {
      const { key, channel, cell } = await renderTable(true);
      fireEvent.drop(cell("value"), DRAG);
      await waitFor(async () => {
        const { rows } = await client.tables.retrieve(key);
        expect(rows.map((r) => r.cells.map((c) => c.config))).toEqual([
          [TEXT, { ...VALUE, channel }],
        ]);
      });
    });

    it("should add a row bound to a channel dropped outside a value cell", async () => {
      const { key, channel, surface } = await renderTable(true);
      fireEvent.drop(surface, DRAG);
      await waitFor(async () => {
        const { rows } = await client.tables.retrieve(key);
        expect(rows).toHaveLength(2);
        expect(rows[1].size).toBe(40);
        expect(rows[1].cells.map((c) => c.config)).toEqual([
          table.textCellConfigZ.parse({ variant: "text" }),
          { ...VALUE, channel },
        ]);
      });
    });

    it("should not change a table that is not editable", async () => {
      const { key, cell } = await renderTable(false);
      fireEvent.drop(cell("value"), DRAG);
      await expectAlways(async () => {
        const { rows } = await client.tables.retrieve(key);
        expect(rows.map((r) => r.cells.map((c) => c.config))).toEqual([[TEXT, VALUE]]);
      });
    });
  });
});
