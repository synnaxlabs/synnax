// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scale } from "@/schematic/node/general/scale";

const BLUE: schematic.ScaleNodeConfig["barColor"] = {
  type: "fixed",
  value: color.construct("#0000ff"),
};

const renderPreview = (config: Partial<schematic.ScaleNodeConfig>): HTMLElement =>
  render(
    <Scale.spec.Preview
      {...schematic.scaleNodeConfigZ.parse({ variant: "scale", ...config })}
    />,
  ).container;

const fills = (container: HTMLElement): (string | null)[] =>
  [...container.querySelectorAll("rect")].map((r) => r.getAttribute("fill"));

describe("Scale.spec.Preview", () => {
  it("should fill the bar in gray without a color", () => {
    expect(fills(renderPreview({}))).toEqual([
      "var(--pluto-gray-l4)",
      "var(--pluto-gray-l9)",
    ]);
  });

  it("should fill the bar in the color of the scale", () => {
    expect(fills(renderPreview({ barColor: BLUE }))[1]).toBe(
      color.cssString(color.construct("#0000ff")),
    );
  });

  it("should draw ticks unless the scale hides them", () => {
    expect(renderPreview({}).querySelectorAll("line")).toHaveLength(3);
    expect(renderPreview({ scaleHidden: true }).querySelectorAll("line")).toHaveLength(
      0,
    );
  });
});
