// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { fireEvent, screen, within } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import { createAsyncSynnaxWrapper, renderForm } from "@/testutil";
import { Readout } from "@/vis/readout";

describe("Channel of a readout", () => {
  const client = createTestClient();
  const term = id.create();
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <CreatePromptStub>{children}</CreatePromptStub>
      </Base>
    );
    await client.channels.create(
      [DataType.FLOAT32, DataType.VIDEO].map((dataType) => ({
        name: `${term}_${dataType.toString()}`,
        dataType,
        virtual: true,
      })),
    );
  });

  const expectNoVideo = async () => {
    fireEvent.click(await screen.findByRole("button", { name: /channel/i }));
    fireEvent.change(await screen.findByPlaceholderText(/search/i), {
      target: { value: term },
    });
    const list = await screen.findByRole("listbox");
    await within(list).findByText(`${term}_float32`);
    expect(within(list).queryByText(`${term}_video`)).toBeNull();
  };

  it("should offer no video channel in the form of a readout", async () => {
    renderForm(
      <Readout.TelemForm />,
      schematic.readoutNodeConfigZ.parse({ variant: "readout" }),
      schematic.readoutNodeConfigZ,
      wrapper,
    );
    await expectNoVideo();
  });

  it("should offer no video channel in the form of a table cell", async () => {
    renderForm(
      <Cell.ReadoutForm />,
      table.readoutCellConfigZ.parse({ variant: "readout" }),
      table.readoutCellConfigZ,
      wrapper,
    );
    fireEvent.click(await screen.findByText("Telemetry"));
    await expectNoVideo();
  });
});
