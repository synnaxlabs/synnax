// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act } from "@testing-library/react/pure";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { CSS } from "@/css";
import { Input } from "@/input";
import { renderThemed } from "@/styletest";

const open = async (initial: number) => {
  const onChange = vi.fn<(value: number) => void>();
  const Controlled = (): ReactElement => {
    const [value, setValue] = useState(initial);
    return (
      <Input.Slider
        label="Zoom"
        value={value}
        valueText={`${value} of 1`}
        onChange={(next) => {
          onChange(next);
          setValue(next);
        }}
      />
    );
  };
  const { container, getByRole } = await renderThemed(
    <div style={{ width: 200, padding: 20 }}>
      <Controlled />
    </div>,
  );
  const slider = getByRole("slider", { name: "Zoom" });
  const thumb = container.querySelector(`.${CSS.BE("slider", "thumb")}`);
  if (thumb == null) throw new Error("the slider has no thumb");
  const thumbCenter = (): number => {
    const { left, width } = thumb.getBoundingClientRect();
    return left + width / 2 - slider.element().getBoundingClientRect().left;
  };
  return { slider, onChange, thumbCenter };
};

describe("Input.Slider", () => {
  it("should move the thumb under a press", async () => {
    const { slider, onChange, thumbCenter } = await open(0);
    const { width } = slider.element().getBoundingClientRect();
    expect(thumbCenter()).toBeCloseTo(0, 0);
    await userEvent.click(slider, { position: { x: width * 0.75, y: 5 } });
    expect(onChange.mock.lastCall?.[0]).toBeCloseTo(0.75);
    expect(thumbCenter()).toBeCloseTo(width * 0.75, 0);
  });

  it("should stop at the end of the track with the arrow keys", async () => {
    const { slider, onChange } = await open(0.95);
    act(() => (slider.element() as HTMLElement).focus());
    await userEvent.keyboard("{ArrowLeft}");
    expect(onChange.mock.lastCall?.[0]).toBeCloseTo(0.94);
    await userEvent.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(onChange.mock.lastCall?.[0]).toEqual(1);
  });
});
