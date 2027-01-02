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
import { id } from "@synnaxlabs/x";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Schematic } from "@/schematic";
import { Menu } from "@/schematic/menu";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const Opener = ({ value }: { value: Menu.ContextValue }): ReactElement => {
  const ctx = Base.useContextMenu();
  const { undo } = Schematic.useUndo({});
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

describe("Schematic.Menu.UnitsItem", () => {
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
    const { key } = await client.schematics.create({
      project: project.key,
      name: `menu ${id.create()}`,
      nodes: [
        {
          key: "gauge",
          position: { x: 0, y: 0 },
          config: { variant: "gauge", channel: psi, bounds: { lower: 0, upper: 1000 } },
        },
        {
          key: "setpoint",
          position: { x: 0, y: 100 },
          config: { variant: "setpoint", commandChannel: psi, units: "kPa" },
        },
        { key: "button", position: { x: 0, y: 200 }, config: { variant: "button" } },
      ],
      edges: [],
    });
    const Loaded = (): ReactElement => {
      Schematic.useEnsure({ key });
      return (
        <Opener
          value={{
            editable: true,
            target: "symbols",
            keys: ["gauge", "setpoint", "button"],
            pointed: null,
            node: null,
            select: vi.fn(),
            selectAll: vi.fn(),
            selectKind: vi.fn(),
            cut: vi.fn(),
            copy: vi.fn(),
            paste: vi.fn(),
            duplicate: vi.fn(),
            group: vi.fn(),
            ungroup: vi.fn(),
            remove: vi.fn(),
            locked: false,
            toggleLock: vi.fn(),
            unlockAll: vi.fn(),
            ...props,
          }}
        />
      );
    };
    const c = await render(
      <Wrapper>
        <Schematic.Scope.Provider value={key}>
          <Loaded />
        </Schematic.Scope.Provider>
      </Wrapper>,
    );
    await userEvent.click(c.getByText("Opener"), { button: "right" });
    await expect.element(c.getByRole("menuitem", { name: "First" })).toBeVisible();
    const shown = () => {
      const s = client.schematics.watch(key).getCached();
      if (!query.isLive(s)) return null;
      return s.nodes.flatMap(({ config }) =>
        "units" in config ? [[config.variant, config.units]] : [],
      );
    };
    const upper = () => {
      const s = client.schematics.watch(key).getCached();
      const config = query.isLive(s) ? s.nodes[0].config : undefined;
      return config?.variant === "gauge" ? Math.round(config.bounds.upper) : null;
    };
    return { c, shown, upper };
  };

  it("should change every selected symbol in one step", async () => {
    const { c, shown, upper } = await open({});
    await userEvent.click(c.getByRole("menuitem", { name: "Units" }));
    await userEvent.click(c.getByRole("option", { name: /^bar/ }));
    await expect.poll(shown).toEqual([
      ["gauge", "bar"],
      ["setpoint", "bar"],
    ]);
    expect(upper()).toBe(69);
    await userEvent.click(c.getByText("Undo"));
    await expect.poll(shown).toEqual([
      ["gauge", ""],
      ["setpoint", "kPa"],
    ]);
    expect(upper()).toBe(1000);
  });

  it("should offer no unit in view mode", async () => {
    const { c } = await open({ editable: false, target: "symbol", keys: ["gauge"] });
    await client.channels.retrieve(psi);
    expect(c.getByRole("menuitem", { name: "Units" }).query()).toBeNull();
  });
});
