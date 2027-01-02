// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeAll, describe, expect, it, vi } from "vitest";

import { Flow } from "@/schematic/flow";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Coil } from "@/schematic/node/vessels/coil";
import { Tank } from "@/schematic/node/vessels/tank";
import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";
import type { Properties } from "@/vis/properties";

const path = deep.path<schematic.TankNodeConfig>();

const createTank = (channel: channel.Key): schematic.TankNodeConfig =>
  schematic.tankNodeConfigZ.parse({ variant: "tank", channel });

const renderTab = (
  config: schematic.TankNodeConfig,
  wrapper: FC<PropsWithChildren>,
  tab: Properties.TabKey = "style",
) =>
  renderForm(
    <Tank.spec.Form tab={tab} onTabChange={vi.fn()} />,
    config,
    schematic.tankNodeConfigZ,
    wrapper,
  );

const checked = (el: HTMLElement): boolean => {
  assert(el instanceof HTMLInputElement);
  return el.checked;
};

const inputValue = (el: HTMLElement): string => {
  assert(el instanceof HTMLInputElement);
  return el.value;
};

describe("Tank style form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  it("should show the 50 by 10 radius when the tank radius is absent", () => {
    const { getByLabelText } = renderForm(
      <Tank.spec.Form />,
      schematic.tankNodeConfigZ.parse({ variant: "tank" }),
      schematic.tankNodeConfigZ,
      wrapper,
    );
    expect(inputValue(getByLabelText("X border radius"))).toBe("50");
    expect(inputValue(getByLabelText("Y border radius"))).toBe("10");
  });
});

describe("Tank shape and heads form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  const renderStyle = (config: Partial<schematic.TankNodeConfig> = {}) =>
    renderForm(
      <Tank.spec.Form />,
      schematic.tankNodeConfigZ.parse({ variant: "tank", ...config }),
      schematic.tankNodeConfigZ,
      wrapper,
    );

  it("should show a tank with no shape or heads standing, with its corner radius", () => {
    const { getByText, getByLabelText } = renderStyle();
    expect(getByText("Vertical")).toBeTruthy();
    expect(getByText("Corner radius")).toBeTruthy();
    expect(getByLabelText("X border radius")).toBeTruthy();
  });

  it("should hide the border radius while the tank has heads", () => {
    const { queryByLabelText, getByText } = renderStyle({ heads: "dished" });
    expect(getByText("Dished")).toBeTruthy();
    expect(queryByLabelText("X border radius")).toBeNull();
    expect(queryByLabelText("Y border radius")).toBeNull();
  });

  it("should hide the heads and the border radius of a sphere", () => {
    const { queryByText, queryByLabelText } = renderStyle({ shape: "sphere" });
    expect(queryByText("Heads")).toBeNull();
    expect(queryByLabelText("X border radius")).toBeNull();
  });
});

describe("Tank size form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  it.each([
    ["Width", "no coil", path.dimensions.width, 10],
    ["Height", "no coil", path.dimensions.height, 10],
    ["Width", "a coil", path.dimensions.width, Coil.minTankWidth("vertical")],
    ["Height", "a coil", path.dimensions.height, Coil.MIN_TANK_HEIGHT],
  ])(
    "should stop the %s of a tank with %s at its least size",
    (label, coil, field, least) => {
      const hosts: Accessories.Hosts = {
        coiled: new Set(coil === "a coil" ? ["t1"] : []),
        jacketed: new Set(),
        fitted: new Set(),
      };
      const { getByLabelText, value } = renderForm(
        <Accessories.HostsProvider value={hosts}>
          <Tank.spec.Form nodeKey="t1" />
        </Accessories.HostsProvider>,
        schematic.tankNodeConfigZ.parse({ variant: "tank" }),
        schematic.tankNodeConfigZ,
        wrapper,
      );
      const input = getByLabelText(label);
      fireEvent.change(input, { target: { value: "0" } });
      fireEvent.blur(input);
      expect(value(field)).toBe(least);
    },
  );
});

describe("Tank supports form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  const renderStyle = (config: Partial<schematic.TankNodeConfig> = {}) =>
    renderForm(
      <Tank.spec.Form />,
      schematic.tankNodeConfigZ.parse({ variant: "tank", ...config }),
      schematic.tankNodeConfigZ,
      wrapper,
    );

  it("should show No supports for a tank with no supports", () => {
    const { getByText } = renderStyle();
    expect(getByText("Supports")).toBeTruthy();
    expect(getByText("No supports")).toBeTruthy();
  });

  it("should show the supports a tank draws when its shape does not take the stored ones", () => {
    const { getByText, value } = renderStyle({ shape: "horizontal", supports: "legs" });
    expect(getByText("Saddles")).toBeTruthy();
    expect(value(path.supports)).toBe("legs");
  });

  it("should show supports for a sphere", () => {
    const { getByText } = renderStyle({ shape: "sphere", supports: "skirt" });
    expect(getByText("Skirt")).toBeTruthy();
  });
});

describe("Tank display form", () => {
  const wrapper = createSynnaxWrapper({ client: null });
  const DISPLAY = ["Fill", "Readout", "Scale"];
  const create = (
    input: Partial<schematic.TankNodeConfig> = {},
  ): schematic.TankNodeConfig => ({ ...createTank(7), ...input });
  const tabsOf = ({ getAllByRole }: ReturnType<typeof renderTab>): string[] =>
    getAllByRole("tab").map((el) => el.textContent ?? "");

  it("should offer the display only while the tank reads a channel", () => {
    const empty = renderTab(createTank(0), wrapper);
    for (const name of DISPLAY)
      expect(empty.queryByRole("checkbox", { name })).toBeNull();
    empty.unmount();
    const { getByRole } = renderTab(createTank(7), wrapper);
    expect(DISPLAY.map((name) => checked(getByRole("checkbox", { name })))).toEqual([
      true,
      false,
      false,
    ]);
  });

  it("should offer a jacket its fill, with no readout and no scale", async () => {
    const { getByRole, queryByRole, queryByText, value } = renderTab(
      create({
        jacketCoverage: 60,
        levelHidden: true,
        readoutVisible: true,
        scaleVisible: true,
      }),
      wrapper,
    );
    for (const name of ["Readout", "Scale", "Scale numbers"])
      expect(queryByRole("checkbox", { name })).toBeNull();
    expect(queryByText("Scale side")).toBeNull();
    expect(queryByRole("tab", { name: "Redline" })).toBeNull();
    fireEvent.click(getByRole("checkbox", { name: "Fill" }));
    await waitFor(() => expect(value(path.levelHidden)).toBe(false));
  });

  it("should turn the readout and the scale on apart from each other", async () => {
    const { getByRole, value } = renderTab(create(), wrapper);
    fireEvent.click(getByRole("checkbox", { name: "Scale" }));
    await waitFor(() => expect(value(path.scaleVisible)).toBe(true));
    expect(value(path.readoutVisible)).toBe(false);
    fireEvent.click(getByRole("checkbox", { name: "Readout" }));
    await waitFor(() => expect(value(path.readoutVisible)).toBe(true));
    expect(value(path.scaleVisible)).toBe(true);
  });

  it("should pick the side and the numbers of a scale that shows", async () => {
    const off = renderTab(create(), wrapper);
    expect(off.queryByRole("button", { name: "Left" })).toBeNull();
    off.unmount();
    const { getByRole, value } = renderTab(create({ scaleVisible: true }), wrapper);
    fireEvent.click(getByRole("button", { name: "Left" }));
    await waitFor(() => expect(value(path.scaleSide)).toBe("left"));
    fireEvent.click(getByRole("checkbox", { name: "Scale numbers" }));
    await waitFor(() => expect(value(path.ticksHidden)).toBe(true));
  });

  it.each<[string, Partial<schematic.TankNodeConfig>, boolean]>([
    ["neither", {}, false],
    ["the readout", { readoutVisible: true }, true],
    ["the scale", { scaleVisible: true }, true],
  ])("should offer the limits while the tank shows %s: %s", (_, input, limits) => {
    expect(tabsOf(renderTab(create(input), wrapper)).includes("Redline")).toBe(limits);
  });

  it.each([
    [false, false],
    [true, true],
  ])("should offer a target with the scale on %s: %s", (scaleVisible, target) => {
    const { queryByText } = renderTab(create({ scaleVisible }), wrapper, "telemetry");
    expect(queryByText("Target") != null).toBe(target);
  });
});

describe("Tank level color form", () => {
  const wrapper = createSynnaxWrapper({ client: null });
  const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
  const levelOver = (wall: color.Color): string =>
    color.cssString(color.over(wall, LIGHT.colors.gray.l0, Flow.TINT.level));

  // The color that the swatch of the Level field shows.
  const shownFor = (stroke?: string): string => {
    const { container } = renderTab(
      {
        ...createTank(7),
        strokeColor:
          stroke == null
            ? undefined
            : { type: "fixed", value: color.construct(stroke) },
      },
      wrapper,
    );
    const item = Array.from(container.querySelectorAll(".lyra-input__item")).find(
      (el) => el.querySelector("label")?.textContent?.trim() === "Level",
    );
    const swatch = item?.querySelector<HTMLElement>(".lyra-color-swatch");
    assert(swatch != null, "no color field labeled Level");
    return swatch.style.getPropertyValue("--pluto-swatch-color");
  };

  it("should show the tint of the default color for a tank with no color", () => {
    expect(shownFor()).toBe(levelOver(theme.symbolColor(LIGHT)));
  });

  it("should show the tint of the color of the wall", () => {
    expect(shownFor("#336699")).toBe(levelOver(theme.symbolColor(LIGHT, "#336699")));
  });
});

describe("Tank channel", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  let ch: channel.Channel;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
  });

  it("should store 0 when the channel is cleared", async () => {
    const { findByLabelText, value } = renderTab(
      createTank(ch.key),
      wrapper,
      "telemetry",
    );
    fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
    await waitFor(() => expect(value(path.channel)).toBe(0));
  });
});

describe("Tank nozzles form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  const renderStyle = (nozzles: Record<string, schematic.Nozzle> = {}) =>
    renderForm(
      <Tank.spec.Form />,
      schematic.tankNodeConfigZ.parse({ variant: "tank", nozzles }),
      schematic.tankNodeConfigZ,
      wrapper,
    );

  const NOZZLES: Record<string, schematic.Nozzle> = {
    b: { edge: "left", at: 0.3, blind: false },
    a: { edge: "top", at: 0.65, blind: true, ends: "welded" },
  };

  it("should show no nozzles for a tank that places none", () => {
    const { queryByText } = renderStyle();
    expect(queryByText("Nozzles")).toBeNull();
  });

  it("should list the nozzles by side, then along it", () => {
    const { getByText, getAllByText } = renderStyle(NOZZLES);
    expect(getByText("Nozzles")).toBeTruthy();
    const top = getByText("Top 65%");
    const left = getByText("Left 30%");
    expect(
      top.compareDocumentPosition(left) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(getAllByText("Blind")).toHaveLength(2);
    expect(getByText("Welded")).toBeTruthy();
    expect(getByText("Tank default")).toBeTruthy();
  });

  it("should set a nozzle blind and keep the others", async () => {
    const { getAllByRole, value } = renderStyle(NOZZLES);
    const [, left] = getAllByRole("checkbox");
    fireEvent.click(left);
    await waitFor(() =>
      expect(value(path.nozzles)).toEqual({
        ...NOZZLES,
        b: { ...NOZZLES.b, blind: true },
      }),
    );
  });
});
