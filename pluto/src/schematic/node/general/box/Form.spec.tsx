// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Box } from "@/schematic/node/general/box";
import { createSynnaxWrapper, renderForm } from "@/testutil";

const path = deep.path<schematic.BoxNodeConfig>();

const renderBoxForm = (config: Partial<schematic.BoxNodeConfig> = {}) =>
  renderForm(
    <Box.spec.Form />,
    schematic.boxNodeConfigZ.parse({ variant: "box", ...config }),
    schematic.boxNodeConfigZ,
    createSynnaxWrapper({ client: null }),
  );

const inputValue = (el: HTMLElement): string => {
  assert(el instanceof HTMLInputElement);
  return el.value;
};

describe("Box form", () => {
  it("should show a 3 px radius when the radius is absent", () => {
    const { getByLabelText } = renderBoxForm();
    expect(inputValue(getByLabelText("Border radius"))).toBe("3");
  });

  it.each([
    ["Border radius", path.borderRadius],
    ["Width", path.dimensions.width],
    ["Height", path.dimensions.height],
  ])("should show and store the %s", (label, field) => {
    const { getByLabelText, value } = renderBoxForm({
      borderRadius: 12,
      dimensions: { width: 12, height: 12 },
    });
    const input = getByLabelText(label);
    expect(inputValue(input)).toBe("12");
    fireEvent.change(input, { target: { value: "20" } });
    fireEvent.blur(input);
    expect(value(field)).toBe(20);
  });
});
