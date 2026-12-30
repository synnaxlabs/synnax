// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Portal } from "@synnaxlabs/lyra/portal";
import { id } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Indicator } from "@/table/indicator";
import { ValueFactory } from "@/table/testutil";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const COLUMN_COUNT = 30;
const COLUMN_SIZE = 72;

// The canvas x of the first column in view at a scroll offset. The row indicators take
// the space before the first column.
const firstX = (scroll: number): number => {
  const x = Indicator.SIZE - scroll;
  const hidden = Math.max(0, Math.floor(-x / COLUMN_SIZE));
  return x + hidden * COLUMN_SIZE;
};

interface TabProps {
  tableKey: string;
  /** False while another tab of the leaf is selected. */
  selected: boolean;
}

// Hosts the table as a tab of the panel mosaic does.
const Tab = ({ tableKey, selected }: TabProps): ReactElement => (
  <Portal.Context>
    <Portal.In itemKey="tab">
      <Table.Suspended tableKey={tableKey}>
        <Table.Table visible={selected} style={{ width: "100%", height: "100%" }} />
      </Table.Suspended>
    </Portal.In>
    <div style={{ position: "relative", width: 400, height: 300 }}>
      {selected && <Portal.Out itemKey="tab" style={{ height: "100%" }} />}
    </div>
  </Portal.Context>
);

describe("Table in a tab", () => {
  it("should draw the cells in view after its tab hides and shows", async () => {
    const recorder = canvasTest.record();
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...aetherTable.REGISTRY,
        ...value.REGISTRY,
        ...bandStrip.REGISTRY,
        ...setpoint.REGISTRY,
      },
      renderContext: recorder,
      telemFactories: [new ValueFactory()],
      controlled: true,
    });
    const project = await client.projects.create({ name: `tab ${id.create()}` });
    const { key } = await client.tables.create({
      project: project.key,
      name: "tab_table",
      rows: [
        {
          key: "r0",
          size: 36,
          cells: Array.from({ length: COLUMN_COUNT }, (_, i) => ({
            key: `c${i}`,
            config: { variant: "readout" as const, level: "h5" as const },
          })),
        },
      ],
      columns: Array.from({ length: COLUMN_COUNT }, () => ({ size: COLUMN_SIZE })),
    });
    await renderResolved(() => Table.useEnsure({ key }), wrapper);
    const { container, rerender } = render(<Tab tableKey={key} selected />, {
      wrapper,
    });
    const scroller = await waitFor(() => {
      const el = container.querySelector(".pluto-table-surface__scroll");
      if (el == null) throw new Error("the table did not render");
      return el;
    });

    // Draws the last frame the table asked for, and returns the canvas x of each cell
    // it drew.
    const drawnXs = (): number[] => {
      const request = recorder.loopCalls.at(-1)?.args[0] as
        { render: () => unknown } | undefined;
      const { calls } = recorder.upper2d.raw;
      const start = calls.length;
      request?.render();
      return calls
        .slice(start)
        .filter(({ op }) => op === "setTransform")
        .map(({ args }) => (args as number[])[4]);
    };

    scroller.scrollTo({ left: 1500, behavior: "instant" });
    await expect.poll(() => drawnXs()[0]).toBe(firstX(1500));

    await act(async () => rerender(<Tab tableKey={key} selected={false} />));
    await act(async () => rerender(<Tab tableKey={key} selected />));

    await expect.poll(() => drawnXs().length).toBeGreaterThan(0);
    // The canvas must draw at the offset that the page shows.
    expect(drawnXs()[0]).toBe(firstX(scroller.scrollLeft));
  });
});
