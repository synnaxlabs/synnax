// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { id, uuid } from "@synnaxlabs/x";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render, type RenderResult } from "vitest-browser-react";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Unit } from "@/unit";

const client = createTestClient();

const createChannel = async (unit: string): Promise<channel.Key> => {
  const { key } = await client.channels.create({
    name: `menu_${id.create()}`,
    dataType: DataType.FLOAT64,
    virtual: true,
    unit,
  });
  return key;
};

const Opener = (props: Unit.MenuItemProps<string, Unit.Target>): ReactElement => {
  const ctx = Menu.useContextMenu();
  const menu = () => (
    <Menu.Menu>
      <Menu.Item itemKey="first">First</Menu.Item>
      <Unit.MenuItem {...props} />
    </Menu.Menu>
  );
  return (
    <Menu.ContextMenu menu={menu} {...ctx}>
      <button onContextMenu={ctx.open}>Opener</button>
    </Menu.ContextMenu>
  );
};

describe("Unit.MenuItem", () => {
  let wrapper: FC<PropsWithChildren>;
  let psi: channel.Key;
  let bar: channel.Key;
  let celsius: channel.Key;
  let none: channel.Key;

  beforeAll(async () => {
    // The default window has no room for a submenu beside its menu. A submenu that
    // opens on the hover before a click then covers the item and takes the click.
    await page.viewport(1600, 900);
    wrapper = await createAsyncSynnaxWrapper({ client });
    [psi, bar, celsius, none] = await Promise.all(
      ["psi", "bar", "\u00b0C", ""].map(createChannel),
    );
  });

  const open = async (targets: Record<string, Unit.Target>) => {
    const handleChange = vi.fn<Unit.MenuItemProps<string, Unit.Target>["onChange"]>();
    const c = await render(
      <Opener targets={new Map(Object.entries(targets))} onChange={handleChange} />,
      { wrapper },
    );
    await userEvent.click(c.getByText("Opener"), { button: "right" });
    await expect.element(c.getByRole("menuitem", { name: "First" })).toBeVisible();
    return { c, handleChange };
  };

  const units = (c: RenderResult) => c.getByRole("menuitem", { name: "Units" });

  const pick = async (c: RenderResult, name: RegExp): Promise<void> => {
    await userEvent.click(units(c));
    await userEvent.click(c.getByRole("option", { name }));
  };

  it("should convert the numbers of each target from its own unit", async () => {
    const { c, handleChange } = await open({
      a: { channel: psi, units: "", bounds: { lower: 0, upper: 1000 } },
      b: { commandChannel: bar, units: "kPa", bounds: { lower: 0, upper: 100 } },
    });
    await pick(c, /^bar/);
    expect(handleChange).toHaveBeenCalledOnce();
    const next = handleChange.mock.calls[0][0];
    expect(next.get("a")).toMatchObject({ units: "bar", channel: psi });
    expect(next.get("a")?.bounds?.upper).toBeCloseTo(68.94757, 5);
    expect(next.get("b")).toMatchObject({
      units: "bar",
      bounds: { lower: 0, upper: 1 },
    });
  });

  it("should mark the unit that the targets share", async () => {
    const { c } = await open({
      a: { channel: psi, units: "kPa" },
      b: { channel: bar, units: "kPa" },
    });
    await userEvent.click(units(c));
    await expect
      .element(c.getByRole("option", { name: /^kPa/ }))
      .toHaveAttribute("aria-selected", "true");
  });

  it("should mark no unit when the targets show different ones", async () => {
    const { c } = await open({
      a: { channel: psi, units: "kPa" },
      b: { channel: bar, units: "" },
    });
    await userEvent.click(units(c));
    await expect
      .element(c.getByRole("option", { name: /^Unit of each channel/ }))
      .toBeVisible();
    expect(c.getByRole("option", { selected: true }).query()).toBeNull();
  });

  it("should go back to the unit of the channel on Auto", async () => {
    const { c, handleChange } = await open({
      a: { channel: psi, units: "bar", bounds: { lower: 0, upper: 50 } },
    });
    await pick(c, /^psi.*Auto/);
    const next = handleChange.mock.calls[0][0].get("a");
    expect(next?.units).toBe("");
    expect(next?.bounds?.upper).toBeCloseTo(725.18869, 4);
  });

  it("should close the whole menu on a pick", async () => {
    const { c } = await open({ a: { channel: psi, units: "" } });
    await pick(c, /^bar/);
    await expect.poll(() => c.getByRole("menuitem").query()).toBeNull();
  });

  it("should leave out a target with names, or whose channel has no unit", async () => {
    const { c, handleChange } = await open({
      a: { channel: psi, units: "" },
      b: { channel: none, units: "of max" },
      c: { channel: 0, units: "" },
      d: { commandChannel: bar, units: "", enumeration: uuid.create() },
    });
    await pick(c, /^bar/);
    expect([...handleChange.mock.calls[0][0].keys()]).toEqual(["a"]);
  });

  // The menu asks the Core for the channels, so a positive control shows that it has
  // answered before the item is found missing.
  it.each([
    ["the targets measure different things", () => ({ a: psi, b: celsius })],
    ["no channel has a unit", () => ({ a: none })],
  ])("should render nothing when %s", async (_, channels) => {
    const known = await open({ a: { channel: psi, units: "" } });
    await expect.element(units(known.c)).toBeVisible();
    await known.c.unmount();
    const { c } = await open(
      Object.fromEntries(
        Object.entries(channels()).map(([k, channel]) => [k, { channel, units: "" }]),
      ),
    );
    await client.channels.retrieve(Object.values(channels()));
    expect(units(c).query()).toBeNull();
  });
});
