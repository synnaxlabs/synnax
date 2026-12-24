// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fillInPage } from "@synnaxlabs/lyra/testutil";
import { deep, TimeSpan } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Cell } from "@/table/cells";
import { createSynnaxWrapper } from "@/testutil";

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
      <Form.Form<typeof table.readoutCellConfigZ> {...methods}>{children}</Form.Form>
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
