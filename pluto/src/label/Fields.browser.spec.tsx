// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Theming } from "@synnaxlabs/lyra/theming";
import { act, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Label } from "@/label";
import { createSynnaxWrapper } from "@/testutil";

const rect = (label: string): DOMRect => {
  const el = screen.getByLabelText(label);
  return (el.closest(".lyra-input") ?? el).getBoundingClientRect();
};

const middle = ({ top, height }: DOMRect): number => top + height / 2;

describe("Label.Fields", () => {
  it.each([
    ["the default level", "13px", {}],
    ["level h3", "21px", { variant: "text", level: "h3" }],
  ] satisfies [string, string, Label.FieldsProps][])(
    "should center the color on the name with and without an error at %s",
    (_, size, props) => {
      let validate = (): boolean => true;
      const Fields = (): ReactElement => {
        const { form } = Label.useCreateForm({ query: null });
        validate = () => form.validate();
        return (
          <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
            <Form.Form<typeof Label.createFormSchema> {...form}>
              <Label.Fields {...props} />
            </Form.Form>
          </Theming.Provider>
        );
      };
      render(<Fields />, { wrapper: createSynnaxWrapper({ client: null }) });
      // The theme gives the levels their sizes.
      expect(getComputedStyle(screen.getByLabelText("Label name")).fontSize).toBe(size);
      const color = rect("Label color");
      const name = rect("Label name");
      expect(middle(color)).toBeCloseTo(middle(name), 0);
      act(() => {
        validate();
      });
      const help = screen.getByText("Name is required").getBoundingClientRect();
      expect(rect("Label color").toJSON()).toEqual(color.toJSON());
      expect(rect("Label name").toJSON()).toEqual(name.toJSON());
      expect(help.top).toBeGreaterThanOrEqual(name.bottom);
      expect(help.left).toBeGreaterThanOrEqual(name.left);
    },
  );
});
