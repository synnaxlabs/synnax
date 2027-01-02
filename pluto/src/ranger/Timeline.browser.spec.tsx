// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fillInPage, pressInPage } from "@synnaxlabs/lyra/testutil";
import { type StringTimeRange, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Ranger } from "@/ranger";

const { HOUR } = TimeSpan;
const { MAX } = TimeStamp;

const range = (start: TimeStamp, end: TimeStamp): StringTimeRange =>
  new TimeRange(start, end).string;

const triggers = (container: HTMLElement): NodeListOf<HTMLElement> =>
  container.querySelectorAll(".lyra-time-editor__trigger");

/** @returns true if the two elements share a line, by vertical overlap. */
const shareLine = (a: Element, b: Element): boolean => {
  const ra = a.getBoundingClientRect();
  const rb = b.getBoundingClientRect();
  return ra.top < rb.bottom && rb.top < ra.bottom;
};

describe("Ranger.Timeline", () => {
  it("should keep each word on the line of the time it names", async () => {
    const now = TimeStamp.now();
    const { container } = await renderThemed(
      <div>
        <Ranger.Timeline
          value={range(now.sub(HOUR.mult(2)), now.sub(HOUR))}
          onChange={() => {}}
        />
      </div>,
    );
    const frame = container.firstElementChild as HTMLElement;
    const words = [
      ...container.querySelectorAll(
        `.${CSS.BE("range-timeline", "word")}, .${CSS.BE("range-timeline", "dot")}`,
      ),
    ];
    expect(words.length).toBe(3);
    for (let width = 160; width <= 640; width += 8) {
      frame.style.width = `${width}px`;
      for (const word of words) {
        const time = word.nextElementSibling;
        if (time == null) throw new Error(`no time after ${word.textContent}`);
        expect(shareLine(word, time), `${word.textContent} at ${width}px`).toBe(true);
      }
    }
  });

  it("should name the menu of the stage", async () => {
    const now = TimeStamp.now();
    await renderThemed(
      <Ranger.Timeline
        value={range(now.sub(HOUR.mult(2)), now.sub(HOUR))}
        onChange={() => {}}
      />,
    );
    await clickInPage(page.getByRole("button", { name: "Completed" }));
    await expect.element(page.getByRole("dialog", { name: "Stage" })).toBeVisible();
  });

  it("should offer a planned end once a range is scheduled", async () => {
    const start = TimeStamp.now().truncate(TimeSpan.SECOND).add(HOUR);
    const onChange = vi.fn();
    await renderThemed(
      <Ranger.Timeline value={range(start, MAX)} onChange={onChange} />,
    );
    await clickInPage(page.getByText("Set an end time"));
    await fillInPage(page.getByRole("textbox"), "start + 2h");
    await pressInPage(page.getByRole("textbox"), "Enter");
    expect(onChange).toHaveBeenCalledWith(range(start, start.add(HOUR.mult(2))));
  });

  it("should refuse an end before the start and say why", async () => {
    const start = TimeStamp.now().sub(HOUR.mult(2));
    const onChange = vi.fn();
    await renderThemed(
      <Ranger.Timeline value={range(start, start.add(HOUR))} onChange={onChange} />,
    );
    await clickInPage(page.getByRole("button", { name: /^End, / }));
    await fillInPage(page.getByRole("textbox"), "start - 1h");
    await pressInPage(page.getByRole("textbox"), "Enter");
    await expect
      .element(page.getByText("End must not be before the start"))
      .toBeVisible();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should refuse a start after the end and say why", async () => {
    const start = TimeStamp.now().sub(HOUR.mult(2));
    const onChange = vi.fn();
    await renderThemed(
      <Ranger.Timeline value={range(start, start.add(HOUR))} onChange={onChange} />,
    );
    await clickInPage(page.getByRole("button", { name: /^Start, / }));
    await fillInPage(page.getByRole("textbox"), "now");
    await pressInPage(page.getByRole("textbox"), "Enter");
    await expect
      .element(page.getByText("Start must not be after the end"))
      .toBeVisible();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should end a running range at its start on a zero elapsed time", async () => {
    const start = TimeStamp.now().sub(HOUR);
    const onChange = vi.fn();
    const { container } = await renderThemed(
      <Ranger.Timeline value={range(start, MAX)} onChange={onChange} />,
    );
    await clickInPage(triggers(container)[1]);
    await fillInPage(page.getByRole("textbox"), "0s");
    await pressInPage(page.getByRole("textbox"), "Enter");
    expect(onChange).toHaveBeenCalledWith(range(start, start));
  });
});
