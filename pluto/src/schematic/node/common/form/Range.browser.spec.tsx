// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { fireEvent, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Form } from "@/schematic/node/common/form";

const Host = ({ width }: { width: number }): ReactElement => (
  <div style={{ width }}>
    <Form.RangeInput
      label="Range"
      value={{ lower: 0.9, upper: 1.1 }}
      onChange={() => {}}
    />
  </div>
);

const box = (edge: "start" | "end"): DOMRect =>
  page.getByLabelText(`Range ${edge}`).element().getBoundingClientRect();

describe("RangeInput", () => {
  it("should keep the start and end on one line when both fit", async () => {
    await renderThemed(<Host width={400} />);
    await expect.poll(() => box("end").top).toBe(box("start").top);
  });

  it("should put the end under the start in a narrow column", async () => {
    await renderThemed(<Host width={200} />);
    await expect.poll(() => box("end").top).toBeGreaterThan(box("start").top);
    expect(box("end").left).toBe(box("start").left);
  });
});

describe("MatchInput", () => {
  it("should keep the range on the line of the picker while it shows an error", async () => {
    await renderThemed(
      <div style={{ width: 800 }}>
        <Form.MatchInput
          value={{ type: "within", bounds: { lower: 0, upper: 100 } }}
          onChange={() => {}}
        />
      </div>,
    );
    const start = screen.getByLabelText("Match start");
    const picker = screen.getByText("Within");
    const tops = (): number[] =>
      [start, picker].map((el) => el.getBoundingClientRect().top);
    const before = tops();
    fireEvent.change(start, { target: { value: "120" } });
    fireEvent.blur(start);
    await screen.findByText("The range must start below its end");
    expect(tops()).toEqual(before);
  });
});
