// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { bounds, id } from "@synnaxlabs/x";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { render, type RenderResult } from "vitest-browser-react";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Unit } from "@/unit";

const client = createTestClient();

const createChannel = async (unit: string): Promise<channel.Key> => {
  const { key } = await client.channels.create({
    name: `field_${id.create()}`,
    dataType: DataType.FLOAT64,
    virtual: true,
    unit,
  });
  return key;
};

const Controlled = ({
  settings: initial,
  onChange,
  ...rest
}: Unit.FieldProps<Unit.Settings>): ReactElement => {
  const [settings, setSettings] = useState(initial);
  const handleChange = (next: Unit.Settings): void => {
    setSettings(next);
    onChange(next);
  };
  return <Unit.Field {...rest} settings={settings} onChange={handleChange} />;
};

describe("Unit.Field", () => {
  let wrapper: FC<PropsWithChildren>;
  let psi: channel.Key;
  let none: channel.Key;

  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    [psi, none] = await Promise.all(["psi", ""].map(createChannel));
  });

  const open = async (channel: channel.Key, settings: Unit.Settings) => {
    const handleChange = vi.fn<(settings: Unit.Settings) => void>();
    const c = await render(
      <Controlled channel={channel} settings={settings} onChange={handleChange} />,
      { wrapper },
    );
    return { c, handleChange };
  };

  const list = (c: RenderResult) => c.getByRole("button", { name: /^Unit / });
  const text = (c: RenderResult) => c.getByRole("textbox");

  it("should convert the numbers and the unit in one change", async () => {
    const { c, handleChange } = await open(psi, {
      units: "",
      bounds: bounds.construct(0, 1000),
    });
    await userEvent.click(list(c));
    await userEvent.click(c.getByRole("option", { name: /^kPa/ }));
    expect(handleChange).toHaveBeenCalledOnce();
    const [{ units, bounds: next }] = handleChange.mock.calls[0];
    expect(units).toBe("kPa");
    expect(next?.lower).toBe(0);
    expect(next?.upper).toBeCloseTo(6894.757, 3);
    await expect.element(list(c)).toHaveTextContent("kPa");
  });

  it("should show the unit of the channel on Auto", async () => {
    const { c } = await open(psi, { units: "" });
    await expect.element(list(c)).toHaveTextContent("psiAuto");
  });

  it("should take any text, and change no number, for a channel with no unit", async () => {
    const range = bounds.construct(0, 1000);
    const { c, handleChange } = await open(none, { units: "m", bounds: range });
    await userEvent.type(text(c), "m");
    await expect
      .poll(() => handleChange.mock.lastCall?.[0])
      .toEqual({ units: "mm", bounds: range });
    expect(list(c).query()).toBeNull();
  });

  it("should take any text with no channel", async () => {
    const { c, handleChange } = await open(0, { units: "" });
    await userEvent.type(text(c), "of max");
    await expect.poll(() => handleChange.mock.lastCall?.[0].units).toBe("of max");
  });
});
