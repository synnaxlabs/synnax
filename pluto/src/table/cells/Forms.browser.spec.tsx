// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fillInPage } from "@synnaxlabs/lyra/testutil";
import { deep, id, TimeSpan } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ComponentProps, FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import {
  createEntry,
  createEnumeration,
  CreatePromptStub,
} from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  pickOption,
  renderForm,
} from "@/testutil";

const path = deep.path<table.ReadoutCellConfig>();

const SynnaxWrapper = createSynnaxWrapper({ client: null });

let methods: Form.ContextValue<typeof table.readoutCellConfigZ>;

const FormWrapper = ({ children }: PropsWithChildren): ReactElement => {
  methods = Form.use<typeof table.readoutCellConfigZ>({
    values: table.readoutCellConfigZ.parse({ variant: "readout" }),
    schema: table.readoutCellConfigZ,
  });
  return (
    <SynnaxWrapper>
      <CreatePromptStub>
        <Form.Form<typeof table.readoutCellConfigZ> {...methods}>{children}</Form.Form>
      </CreatePromptStub>
    </SynnaxWrapper>
  );
};

describe("ReadoutForm style tab", () => {
  const openTimeSpan = async () => {
    await renderThemed(
      <FormWrapper>
        <Cell.ReadoutForm />
      </FormWrapper>,
    );
    await clickInPage(page.getByText("Style", { exact: true }).first());
    await clickInPage(page.getByLabelText("Visible"));
    return page.getByLabelText("Time span");
  };

  it("should write the time span to the cell config in nanoseconds", async () => {
    const input = await openTimeSpan();
    await fillInPage(input, "5min");
    input.element().blur();
    await expect
      .poll(() => methods.get(path.sparkline.timeSpan).value)
      .toBe(TimeSpan.minutes(5).nanoseconds);
  });

  it("should refuse a time span over an hour", async () => {
    const input = await openTimeSpan();
    await fillInPage(input, "2h");
    await expect
      .element(page.getByText("Time span must be 1h or less"))
      .toBeInTheDocument();
    input.element().blur();
    expect(methods.get(path.sparkline.timeSpan).value).toBe(
      TimeSpan.minutes(2).nanoseconds,
    );
  });
});

describe("ReadoutForm telemetry tab", () => {
  it("should write the staleness timeout to the cell config in nanoseconds", async () => {
    await renderThemed(
      <FormWrapper>
        <Cell.ReadoutForm />
      </FormWrapper>,
    );
    await clickInPage(page.getByText("Telemetry", { exact: true }));
    const input = page.getByLabelText("Timeout");
    await fillInPage(input, "7s");
    input.element().blur();
    await expect
      .poll(() => methods.get(path.stalenessTimeout).value)
      .toBe(TimeSpan.seconds(7).nanoseconds);
  });
});

describe("ReadoutForm kinds", () => {
  const client = createTestClient();

  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <CreatePromptStub>{children}</CreatePromptStub>
      </Base>
    );
  });

  const createChannel = async (dataType: DataType) =>
    await client.channels.create({
      name: `readout_${id.create()}`,
      dataType,
      virtual: true,
    });

  const renderReadoutForm = (
    config: Partial<table.ReadoutCellConfig>,
    tab: ComponentProps<typeof Cell.ReadoutForm>["tab"] = "telemetry",
  ) =>
    renderForm(
      <Cell.ReadoutForm tab={tab} onTabChange={vi.fn()} />,
      table.readoutCellConfigZ.parse({ variant: "readout", ...config }),
      table.readoutCellConfigZ,
      wrapper,
    );

  const NUMBER_FIELDS = ["Averaging window", "Units", "Notation", "Precision"];

  const fields = (): string[] =>
    NUMBER_FIELDS.filter((field) => screen.queryByText(field) != null);

  const tabs = (): string[] =>
    screen.getAllByRole("tab").map((tab) => tab.textContent ?? "");

  it("should offer every field of a number", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const { findByText } = renderReadoutForm({ channel: ch.key });
    await findByText(ch.name);
    expect(fields()).toEqual(NUMBER_FIELDS);
    expect(screen.queryByText("Enumeration")).not.toBeNull();
    expect(tabs()).toEqual(["Telemetry", "Style", "Redline", "Arrange"]);
  });

  it("should offer only the staleness of a text channel", async () => {
    const ch = await createChannel(DataType.STRING);
    renderReadoutForm({ channel: ch.key });
    await waitFor(() => expect(fields()).toEqual([]));
    expect(screen.queryByText("Enumeration")).toBeNull();
    expect(screen.queryByText("Timeout")).not.toBeNull();
    expect(tabs()).toEqual(["Telemetry", "Style", "Arrange"]);
  });

  it("should store a picked enumeration and hide the fields of a number", async () => {
    const ch = await createChannel(DataType.UINT8);
    const names = await createEnumeration(client, [createEntry("Open", 1)]);
    const { findByRole, value } = renderReadoutForm({ channel: ch.key, units: "psi" });
    fireEvent.click(await findByRole("button", { name: "Enumeration" }));
    await pickOption(names.name, "Search enumerations...");
    await waitFor(() => expect(value(path.enumeration)).toBe(names.key));
    expect(fields()).toEqual([]);
    expect(tabs()).toEqual(["Telemetry", "Style", "Arrange"]);
    expect(value(path.units)).toBe("psi");
  });

  it("should offer a sparkline only for a number", async () => {
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Open", 1),
    ]);
    const { findByText, unmount } = renderReadoutForm({}, "style");
    await findByText("Sparkline");
    unmount();
    renderReadoutForm({ enumeration }, "style");
    await screen.findByText("Appearance");
    expect(screen.queryByText("Sparkline")).toBeNull();
  });
});
