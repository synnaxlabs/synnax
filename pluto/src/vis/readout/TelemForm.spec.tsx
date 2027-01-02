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
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";
import * as z from "zod";

import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";
import { Readout } from "@/vis/readout";

const schema = z.object({ precision: z.number().optional() }).loose();
const path = deep.path<z.infer<typeof schema>>();

const typePrecision = (value: string): void => {
  const input = screen
    .getByText("Precision")
    .closest(".lyra-input__item")
    ?.querySelector("input");
  if (input == null) throw new Error("expected a precision input");
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const renderTelemForm = () =>
  renderForm(
    <Readout.TelemForm />,
    { precision: 2, units: "" },
    schema,
    createSynnaxWrapper({ client: null }),
  );

describe("Readout.TelemForm", () => {
  it.each([
    ["2 places when the precision is absent", undefined, "2"],
    ["an explicit precision of 0", 0, "0"],
  ])("should show %s", (_, precision, want) => {
    renderForm(
      <Readout.TelemForm />,
      { precision, units: "" },
      schema,
      createSynnaxWrapper({ client: null }),
    );
    const input = screen
      .getByText("Precision")
      .closest(".lyra-input__item")
      ?.querySelector("input");
    expect(input?.value).toBe(want);
  });

  it("should round a typed fractional precision to a whole number", () => {
    const { value } = renderTelemForm();
    typePrecision("4.6");
    expect(value(path.precision)).toBe(5);
  });

  it("should clamp a typed precision to 17", () => {
    const { value } = renderTelemForm();
    typePrecision("40");
    expect(value(path.precision)).toBe(17);
  });
});

describe("Readout.TelemForm channel", () => {
  const client = createTestClient();
  const valuePath = deep.path<schematic.ReadoutNodeConfig>();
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
    const { findByLabelText, value } = renderForm(
      <Readout.TelemForm />,
      schematic.readoutNodeConfigZ.parse({ variant: "readout", channel: ch.key }),
      schematic.readoutNodeConfigZ,
      wrapper,
    );
    fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
    await waitFor(() => expect(value(valuePath.channel)).toBe(0));
  });
});
