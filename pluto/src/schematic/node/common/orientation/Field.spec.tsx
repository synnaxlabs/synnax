// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, render, screen } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Orientation } from "@/schematic/node/common/orientation";
import { renderForm } from "@/testutil";

const path = deep.path<{ node: schematic.LabeledConfig }>();

const FormWrapper = ({ children }: PropsWithChildren): ReactElement => {
  const methods = Form.use({
    values: { node: { orientation: "top", places: { items: [], sides: [] } } },
  });
  return <Form.Form {...methods}>{children}</Form.Form>;
};

const NOWHERE: schematic.Places = { items: [], sides: [] };
const PLACED = schematic.placesZ.parse({ items: [{ item: "label", side: "bottom" }] });

describe("Orientation.Field", () => {
  it("should render the field with its label", () => {
    render(<Orientation.Field path={path.node} label="Position" />, {
      wrapper: FormWrapper,
    });
    expect(screen.getByText("Position")).toBeTruthy();
  });

  it("should render nothing when both the inner and outer parts hide", () => {
    const { container } = render(
      <Orientation.Field path={path.node} hideInner hideOuter />,
      { wrapper: FormWrapper },
    );
    expect(container.innerHTML).toBe("");
  });

  it("should store the orientation that an arrow picks and keep the places", () => {
    const { getByRole, value } = renderForm(
      <Orientation.Field path={path.node} hideOuter />,
      { node: { orientation: "top", places: PLACED } },
      z.object({ node: z.object({}).loose() }),
    );
    fireEvent.click(getByRole("button", { name: "Right" }));
    expect(value(path.node)).toEqual({
      orientation: "right",
      places: PLACED,
    });
  });

  it.each([
    ["Below", "tank", "bottom"],
    // The side below a symbol that is turned a quarter is the right of its drawing.
    ["Below", "symbol", "right"],
  ] as const)("should place the label %s a %s", (name, variant, side) => {
    const { getByRole, value } = renderForm(
      <Orientation.Field path={path.node} hideInner />,
      { node: { variant, orientation: "bottom", places: NOWHERE } },
      z.object({ node: z.object({}).loose() }),
    );
    fireEvent.click(getByRole("button", { name }));
    expect(value(path.node)).toMatchObject({
      places: { items: [{ item: "label", side }] },
    });
  });

  it("should clear the place of a label that goes back to its start side", () => {
    const { getByRole, value } = renderForm(
      <Orientation.Field
        path={path.node}
        hideInner
        showOuterCenter
        outerStart="center"
      />,
      { node: { variant: "symbol", orientation: "left", places: PLACED } },
      z.object({ node: z.object({}).loose() }),
    );
    fireEvent.click(getByRole("button", { name: "Center" }));
    expect(value(path.node)).toMatchObject({ places: NOWHERE });
  });
});
