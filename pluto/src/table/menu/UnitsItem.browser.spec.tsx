// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Menu as Base } from "@synnaxlabs/lyra/menu";
import { color, id } from "@synnaxlabs/x";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Table } from "@/table";
import { Menu } from "@/table/menu";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const Opener = ({ value }: { value: Menu.ContextValue }): ReactElement => {
  const ctx = Base.useContextMenu();
  const { undo } = Table.useUndo({});
  const menu = () => (
    <Base.Menu>
      <Menu.Context value={value}>
        <Base.Item itemKey="first">First</Base.Item>
        <Menu.UnitsItem />
      </Menu.Context>
    </Base.Menu>
  );
  return (
    <>
      <button onClick={undo}>Undo</button>
      <Base.ContextMenu menu={menu} {...ctx}>
        <button onContextMenu={ctx.open}>Opener</button>
      </Base.ContextMenu>
    </>
  );
};

describe("Table.Menu.UnitsItem", () => {
  let Wrapper: FC<PropsWithChildren>;
  let psi: channel.Key;

  beforeAll(async () => {
    // The default window has no room for a submenu beside its menu. A submenu that
    // opens on the hover before a click then covers the item and takes the click.
    await page.viewport(1600, 900);
    Wrapper = await createAsyncSynnaxWrapper({ client });
    const ch = await client.channels.create({
      name: `menu_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    psi = ch.key;
  });

  const open = async (props: Partial<Menu.ContextValue>) => {
    const project = await client.projects.create({ name: `menu ${id.create()}` });
    const readout = (units: string) => ({
      ...Table.Cell.defaultConfig("readout"),
      channel: psi,
      units,
      redline: color.scaleZ.parse({
        bands: [{ key: "high", threshold: 1000, color: "#FF0000" }],
      }),
    });
    const { key } = await client.tables.create({
      project: project.key,
      name: `menu ${id.create()}`,
      rows: [
        {
          key: "row",
          cells: [
            { key: "a", config: readout("") },
            { key: "b", config: readout("kPa") },
            { key: "c", config: Table.Cell.defaultConfig("text") },
          ],
        },
      ],
      columns: ["1", "2", "3"].map((key) => ({ key })),
    });
    const Loaded = (): ReactElement => {
      Table.useEnsure({ key });
      return (
        <Opener
          value={{
            editable: true,
            cells: ["a", "b", "c"],
            selectAll: vi.fn(),
            selectVariant: vi.fn(),
            editText: vi.fn(),
            cut: vi.fn(),
            copy: vi.fn(),
            paste: vi.fn(),
            erase: vi.fn(),
            insert: vi.fn(),
            remove: vi.fn(),
            ...props,
          }}
        />
      );
    };
    const c = await render(
      <Wrapper>
        <Table.Scope.Provider value={key}>
          <Loaded />
        </Table.Scope.Provider>
      </Wrapper>,
    );
    await userEvent.click(c.getByText("Opener"), { button: "right" });
    await expect.element(c.getByRole("menuitem", { name: "First" })).toBeVisible();
    const shown = () => {
      const table = client.tables.watch(key).getCached();
      if (!query.isLive(table)) return null;
      return table.rows[0].cells.flatMap(({ config }) =>
        "redline" in config
          ? [[config.units, Math.round(config.redline.bands[0].threshold)]]
          : [],
      );
    };
    return { c, shown };
  };

  it("should change every selected cell in one step", async () => {
    const { c, shown } = await open({});
    await userEvent.click(c.getByRole("menuitem", { name: "Units" }));
    await userEvent.click(c.getByRole("option", { name: /^bar/ }));
    await expect.poll(shown).toEqual([
      ["bar", 69],
      ["bar", 10],
    ]);
    await userEvent.click(c.getByText("Undo"));
    await expect.poll(shown).toEqual([
      ["", 1000],
      ["kPa", 1000],
    ]);
  });

  it("should offer no unit in view mode", async () => {
    const { c } = await open({ editable: false, cells: ["a"] });
    await client.channels.retrieve(psi);
    expect(c.getByRole("menuitem", { name: "Units" }).query()).toBeNull();
  });
});
