// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Portal } from "@synnaxlabs/lyra/portal";
import { withScrollbars } from "@synnaxlabs/lyra/styletest";
import { box, id } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { server } from "vitest/browser";

import { Table } from "@/table";
import { table } from "@/table/aether";
import { Indicator } from "@/table/indicator";
import { ValueFactory } from "@/table/testutil";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";

const client = createTestClient();

const COLUMN_COUNT = 30;
const COLUMN_SIZE = 72;
const ROW_SIZE = 36;

// The canvas x of the first column that starts after the row numbers at a scroll
// offset. The numbers stay in view, and cover the value of the column before it.
const firstX = (scroll: number): number =>
  Indicator.SIZE - scroll + Math.ceil(scroll / COLUMN_SIZE) * COLUMN_SIZE;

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

const setup = async (name: string, rows: number = 1) => {
  const recorder = canvasTest.record();
  const wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...table.REGISTRY,
      ...readout.REGISTRY,
      ...bandStrip.REGISTRY,
      ...setpoint.REGISTRY,
    },
    renderContext: recorder,
    telemFactories: [new ValueFactory()],
    controlled: true,
  });
  const project = await client.projects.create({ name: `${name} ${id.create()}` });
  const { key } = await client.tables.create({
    project: project.key,
    name,
    rows: Array.from({ length: rows }, (_, y) => ({
      key: `r${y}`,
      size: ROW_SIZE,
      cells: Array.from({ length: COLUMN_COUNT }, (_, x) => ({
        key: `c${x}r${y}`,
        config: { variant: "readout" as const },
      })),
    })),
    columns: Array.from({ length: COLUMN_COUNT }, () => ({ size: COLUMN_SIZE })),
  });
  await renderResolved(() => Table.useEnsure({ key }), wrapper);
  const { container, rerender } = render(<Tab tableKey={key} selected />, { wrapper });
  const scroller = await waitFor(() => {
    const el = container.querySelector<HTMLElement>(".pluto-table-surface__scroll");
    if (el == null) throw new Error("the table did not render");
    return el;
  });
  return {
    recorder,
    scroller,
    select: async (selected: boolean) =>
      await act(async () => rerender(<Tab tableKey={key} selected={selected} />)),
    /** The last frame that the table asked for. */
    request: () =>
      recorder.loopCalls.at(-1)?.args[0] as
        { region: box.Box; render: () => unknown } | undefined,
  };
};

describe("Table in a tab", () => {
  it("should draw the cells in view after its tab hides and shows", async () => {
    const { recorder, scroller, select, request } = await setup("tab");

    // Draws the last frame the table asked for, and returns the canvas x of each cell
    // it drew.
    const drawnXs = (): number[] => {
      const { calls } = recorder.upper2d.raw;
      const start = calls.length;
      request()?.render();
      return calls
        .slice(start)
        .filter(({ op }) => op === "setTransform")
        .map(({ args }) => (args as number[])[4]);
    };

    scroller.scrollTo({ left: 1500, behavior: "instant" });
    await expect.poll(() => drawnXs()[0]).toBe(firstX(1500));

    await select(false);
    await select(true);

    await expect.poll(() => drawnXs().length).toBeGreaterThan(0);
    // The canvas must draw at the offset that the page shows.
    expect(drawnXs()[0]).toBe(firstX(scroller.scrollLeft));
  });
});

describe("Table scroll bars", () => {
  it("should draw no value under a scroll bar", async () => {
    await withScrollbars(async () => {
      const { scroller, request } = await setup("bars", 20);
      const { clientWidth: width, clientHeight: height } = scroller;
      // Only WebKit shows a scroll bar here.
      if (server.browser === "webkit") {
        expect(width).toBeLessThan(scroller.offsetWidth);
        expect(height).toBeLessThan(scroller.offsetHeight);
      }
      await expect
        .poll(() => box.dims(request()?.region ?? box.ZERO))
        .toEqual({ width, height });
    });
  });
});
