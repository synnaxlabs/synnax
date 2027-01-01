// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Primitive } from "@/schematic/node/common/primitive";

const ORANGE = color.construct("#ffaa00");
const BLUE = color.construct("#3774d0");

const renderStrip = async (props: Primitive.ControlStripProps) => {
  const { container } = await renderThemed(
    <div className={Primitive.STRIPPED_CLASS} style={{ width: 100 }}>
      <Primitive.ControlStrip {...props} />
    </div>,
  );
  const strip = container.querySelector<HTMLElement>(".pluto-symbol-strip");
  const state = container.querySelector<HTMLElement>(".pluto-symbol-strip__state");
  if (strip == null || state == null) throw new Error("expected a strip");
  return { strip, state };
};

describe("ControlStrip", () => {
  it("should fill from edge to edge with the color of the state", async () => {
    const { strip, state } = await renderStrip({ value: ORANGE });
    expect(computed(state, "background-color")).toBe(resolve(color.hex(ORANGE)));
    expect(state.offsetWidth).toBe(strip.clientWidth);
    expect(state.offsetHeight).toBe(9);
  });

  it("should stay empty for a state with no color", async () => {
    const { strip, state } = await renderStrip({});
    expect(computed(state, "background-color")).toBe(resolve("transparent"));
    expect(computed(strip, "background-color")).toBe(resolve("var(--pluto-gray-l1)"));
  });

  it("should take a gray border under a control with no color", async () => {
    const { strip } = await renderStrip({ value: ORANGE });
    expect(computed(strip, "border-bottom-color")).toBe(
      resolve("var(--pluto-gray-l6)"),
    );
    expect(getComputedStyle(strip, "::before").content).toBe("none");
  });

  it("should take the color of the control as its border, and part the two", async () => {
    const { strip } = await renderStrip({ value: ORANGE, strokeColor: BLUE });
    expect(computed(strip, "border-bottom-color")).not.toBe(
      resolve("var(--pluto-gray-l6)"),
    );
    const line = getComputedStyle(strip, "::before");
    expect(line.backgroundColor).toBe(resolve("var(--pluto-gray-l0)"));
    expect(line.height).toBe(getComputedStyle(strip).borderBottomWidth);
  });
});
