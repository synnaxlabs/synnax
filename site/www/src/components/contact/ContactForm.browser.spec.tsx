// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { ContactForm } from "@/components/contact/ContactForm";

interface Place {
  /** The space from the field to its error line. */
  above: number;
  /** The space from the error line to the next label or button under it. */
  below: number;
}

const places = (): Place[] => {
  const items = [...document.querySelectorAll("form .lyra-input__item")];
  const starts = [
    ...document.querySelectorAll("form .lyra-input-label, form button"),
  ].map((el) => el.getBoundingClientRect().top);
  return items.map((item) => {
    const field = item.querySelector(".lyra-input")!.getBoundingClientRect();
    const error = item.querySelector(".lyra-input-help-text")!;
    // The box of the text, because the error line can be taller than its text.
    const range = document.createRange();
    range.selectNodeContents(error);
    const { top, bottom } = range.getBoundingClientRect();
    return {
      above: top - field.bottom,
      below: Math.min(...starts.filter((y) => y > top)) - bottom,
    };
  });
};

const height = (): number => document.querySelector("form")!.offsetHeight;

describe("ContactForm", () => {
  afterEach(cleanup);

  it("should put each error right below its field, clear of the next label", async () => {
    render(<ContactForm />);
    const empty = height();
    fireEvent.click(screen.getByText("Send message"));
    await waitFor(() => screen.getByText("Please enter a message"));
    const [first, ...rest] = places();
    expect(rest).toHaveLength(3);
    for (const { above } of rest) expect(above).toBeCloseTo(first.above, 0);
    for (const { above, below } of [first, ...rest])
      expect(below).toBeGreaterThan(2 * above);
    expect(height()).toBe(empty);
  });
});
