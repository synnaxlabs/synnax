// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, DataType, table } from "@synnaxlabs/client";
import { box, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { beforeEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/feature/table";
import {
  client,
  createCellRow,
  createPreloadedState,
  preloadTab,
  renderTable,
  STUB_REGISTRY,
} from "@/feature/table/testutil";
import {
  createControlRegistry,
  inPointer,
  opacityOf,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { Session } from "@/session";
import { getBySelector } from "@/testutil";

const { Content } = Table.TABS[table.TYPE_RESOURCE_ID.type];

await preloadTab();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const WIDTH = 500;
const COUNT = "1 data problem";
const TIMEOUT = { timeout: 5000 };

// The part of a tab that shows the toolbar while the pointer is on it. A plain parent
// keeps it from growing with the page.
const Tab = (): ReactElement =>
  createElement(
    "div",
    null,
    createElement(
      "div",
      { className: "lyra-tabs__content", style: { width: WIDTH, height: 300 } },
      createElement(Content),
    ),
  );

describe("Table problems", () => {
  // The pointer can rest where the count mounts, from the spec before this one.
  beforeEach(async () => await userEvent.unhover(document.body));

  interface Options extends Partial<Session.Table.State> {
    rows?: number;
  }

  /** Renders a table whose first cell reads a channel that sends nothing. */
  const setup = async (columns: number, { rows = 4, ...state }: Options = {}) => {
    const { key: channel } = await client.channels.create({
      name: uniqueName("pressure"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const body = Array.from({ length: rows }, (_, y) => {
      const configs = Array.from({ length: columns }, (_, x) => [
        `${y}-${x}`,
        y === 0 && x === 0
          ? { variant: "readout", channel }
          : { variant: "text", value: `${y}-${x}` },
      ]);
      return createCellRow(Object.fromEntries(configs));
    });
    const rendered = await renderTable(inPointer(Tab), {
      table: {
        columns: body[0].columns,
        rows: body.flatMap(({ rows = [] }, y) =>
          rows.map((row) => ({ ...row, key: `row_${y}` })),
        ),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { editable: false, position: "top_left", ...state }),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
      visible: true,
      connectionStatus: CONNECTED,
    });
    const tab = document.querySelector<HTMLElement>(".lyra-tabs__content");
    assertDefined(tab);
    return { ...rendered, tab };
  };

  const findCount = async (): Promise<HTMLElement> =>
    await screen.findByRole("button", { name: COUNT }, TIMEOUT);

  /**
   * Shows another table until its count comes, then removes it. It starts after the
   * table of the spec, which has then found each problem that it can find.
   */
  const awaitLaterCount = async (): Promise<void> => {
    const { result } = await setup(2);
    await within(result.container).findByRole("button", { name: COUNT }, TIMEOUT);
    result.unmount();
  };

  /** @returns whether a person sees the count. */
  const isSeen = (): boolean =>
    opacityOf(screen.getByRole("button", { name: COUNT })) === 1;

  /** @returns whether the count is over a cell of the table. */
  const covers = (): boolean => {
    const count = box.construct(screen.getByRole("button", { name: COUNT }));
    return [...document.querySelectorAll(".pluto-table__cell")].some(
      (cell) => box.area(box.intersection(count, box.construct(cell))) > 0,
    );
  };

  const expectSeen = async (seen: boolean): Promise<void> => {
    await expect.poll(isSeen).toBe(seen);
    // It hides only where it is over a cell.
    expect(covers()).toBe(!seen);
  };

  it("should always show beside a small table", async () => {
    await setup(2);
    await findCount();
    await expectSeen(true);
  });

  it("should always show below a table that is one short row", async () => {
    await setup(8, { rows: 1 });
    await findCount();
    await expectSeen(true);
  });

  it("should show and hide with the toolbar over a full table", async () => {
    const { tab } = await setup(8);
    await findCount();
    await expectSeen(false);
    await userEvent.hover(tab, { position: { x: 200, y: 200 } });
    await expect.poll(isSeen).toBe(true);
    await userEvent.unhover(document.body);
    await expect.poll(isSeen).toBe(false);
  });

  it("should stay while its list is open", async () => {
    const { tab } = await setup(8);
    const count = await findCount();
    await userEvent.hover(tab, { position: { x: 200, y: 200 } });
    await userEvent.click(count);
    await screen.findByRole("button", { name: /No data yet/ });
    await userEvent.unhover(document.body);
    // The rest of the toolbar fades out, which would take the count with it.
    const [button] = getBySelector(document.body, ".console-controls").children;
    await expect.poll(() => opacityOf(button)).toBe(0);
    expect(isSeen()).toBe(true);
    await userEvent.keyboard("{Escape}");
    await expect
      .poll(() => screen.queryByRole("button", { name: /No data yet/ }))
      .toBeNull();
    // The count holds the focus again, which keeps the toolbar up too.
    act(() => count.blur());
    await expect.poll(isSeen).toBe(false);
  });

  it("should show again once the table moves to the center, under the count", async () => {
    await setup(8);
    await findCount();
    await expectSeen(false);
    fireEvent.contextMenu(screen.getByText("0-1"));
    fireEvent.click(await screen.findByText("Center table"));
    await expectSeen(true);
  });

  it.each(["top_left", "center"] as const)(
    "should follow the width of the panel with the table at %s",
    async (position) => {
      const { tab } = await setup(4, { position });
      // The table fills the height, so only the space beside it holds the count.
      tab.style.height = "156px";
      await findCount();
      await expectSeen(true);
      tab.style.width = "310px";
      await expectSeen(false);
      tab.style.width = `${WIDTH}px`;
      await expectSeen(true);
    },
  );

  it("should follow a column that grows and shrinks", async () => {
    const { key } = await setup(4);
    await findCount();
    await expectSeen(true);
    const { columns } = await client.tables.retrieve(key);
    const resize = async (size: number): Promise<void> => {
      await client.tables.dispatch(key, table.resizeCol({ key: columns[1].key, size }));
    };
    await resize(300);
    await expectSeen(false);
    await resize(72);
    await expectSeen(true);
  });

  it("should keep the count while another tab shows and when it comes back", async () => {
    const { store, panelKey, tabKey } = await setup(2);
    const count = await findCount();
    const select = (key: string): void =>
      act(() => {
        store.dispatch(
          Session.Panel.internalSelectTab({
            key: panelKey,
            tabKey: key,
            // One tab of the panel shows at a time.
            otherTabKeys: [tabKey],
          }),
        );
      });
    select(uuid.create());
    await awaitLaterCount();
    select(tabKey);
    await awaitLaterCount();
    // The same element, so it never left.
    expect(count.isConnected).toBe(true);
    await expectSeen(true);
  });

  it("should show no count while a person edits the table", async () => {
    const { store, key } = await setup(2);
    // The view knows its problems now, so only the edit can hide the count.
    const count = await findCount();
    act(() => {
      store.dispatch(Session.Table.setEditable({ key, editable: true }));
    });
    await expect.poll(() => count.isConnected).toBe(false);
    expect(screen.queryByRole("button", { name: COUNT })).toBeNull();
  });

  it("should show no count in a table that opens for edits", async () => {
    await setup(2, { editable: true });
    await awaitLaterCount();
    expect(screen.queryByRole("button", { name: COUNT })).toBeNull();
  });
});
