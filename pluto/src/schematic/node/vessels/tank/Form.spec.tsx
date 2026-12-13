// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeAll, describe, expect, it } from "vitest";

import { Box } from "@/schematic/node/general/box";
import { Tank } from "@/schematic/node/vessels/tank";
import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";

const path = deep.path<schematic.TankNodeConfig>();

const createTank = (channel: channel.Key): schematic.TankNodeConfig =>
  schematic.tankNodeConfigZ.parse({ variant: "tank", channel });

const renderFill = (
  config: schematic.TankNodeConfig,
  wrapper: FC<PropsWithChildren>,
) => {
  const result = renderForm(
    <Tank.spec.Form />,
    config,
    schematic.tankNodeConfigZ,
    wrapper,
  );
  fireEvent.click(result.getByRole("tab", { name: "Fill" }));
  return result;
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

  it("should show a 3 px radius when the box radius is absent", () => {
    const { getByLabelText } = renderForm(
      <Box.spec.Form />,
      schematic.boxNodeConfigZ.parse({ variant: "box" }),
      schematic.boxNodeConfigZ,
      wrapper,
    );
    expect(inputValue(getByLabelText("Border radius"))).toBe("3");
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

  it("should show no shape or heads for a box", () => {
    const { queryByText } = renderForm(
      <Box.spec.Form />,
      schematic.boxNodeConfigZ.parse({ variant: "box" }),
      schematic.boxNodeConfigZ,
      wrapper,
    );
    expect(queryByText("Shape")).toBeNull();
    expect(queryByText("Heads")).toBeNull();
  });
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

  it("should show no supports for a box", () => {
    const { queryByText } = renderForm(
      <Box.spec.Form />,
      schematic.boxNodeConfigZ.parse({ variant: "box" }),
      schematic.boxNodeConfigZ,
      wrapper,
    );
    expect(queryByText("Supports")).toBeNull();
  });
});

describe("Tank fill form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  it("should hide the display fields when the tank reads no channel", () => {
    const { queryByRole } = renderFill(createTank(0), wrapper);
    expect(queryByRole("checkbox", { name: "Value" })).toBeNull();
  });

  it("should show the display fields when the tank reads a channel", () => {
    const { getByRole } = renderFill(createTank(7), wrapper);
    expect(getByRole("checkbox", { name: "Value" })).toBeTruthy();
  });
});

describe("Tank fill channel", () => {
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
    const { findByLabelText, value } = renderFill(createTank(ch.key), wrapper);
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
