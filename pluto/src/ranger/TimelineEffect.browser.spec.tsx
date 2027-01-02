// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import {
  scheduler,
  type StringTimeRange,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";

import { Ranger } from "@/ranger";

const NOW = TimeStamp.now();
const { DAY, HOUR } = TimeSpan;
const { MAX } = TimeStamp;

const range = (start: TimeStamp, end: TimeStamp): StringTimeRange =>
  new TimeRange(start, end).string;

/** Opens the `index`th time cell of a rendered timeline. */
const openCell = async (container: HTMLElement, index: number): Promise<Locator> => {
  const triggers = container.querySelectorAll(".lyra-time-editor__trigger");
  await userEvent.click(triggers[index]);
  return page.getByRole("textbox");
};

const action = (text: string): Locator => page.getByRole("menuitem", { name: text });

const EDITOR_EFFECT = ".lyra-time-effect";
const STAGE_EFFECT = ".pluto-stage-button__effect";

/** The text the effect footer shows, or null while it is collapsed. */
const effectText = (selector = EDITOR_EFFECT): string | null => {
  const effect = document.querySelector(selector);
  if (effect == null) throw new Error(`no ${selector}`);
  return effect.classList.contains("lyra-time-effect--visible")
    ? effect.textContent
    : null;
};

describe("Ranger.TimelineEffect", () => {
  describe("time editor", () => {
    it("should name the stage a hovered action would land the range in", async () => {
      const { container } = await renderThemed(
        <Ranger.Timeline
          value={range(NOW.add(HOUR), NOW.add(HOUR.mult(2)))}
          onChange={() => {}}
        />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Now"));
      await expect.poll(() => effectText()).toBe("To doIn progress");
    });

    it("should say nothing when a commit leaves the stage and the other end alone", async () => {
      const { container } = await renderThemed(
        <Ranger.Timeline value={range(NOW.sub(HOUR), MAX)} onChange={() => {}} />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Now"));
      // React commits a hover in a later task, and the footer reads null before it.
      await scheduler.nextFrame();
      expect(effectText()).toBeNull();
    });

    it("should describe the highlighted reading when no action is hovered", async () => {
      const { container } = await renderThemed(
        <Ranger.Timeline value={range(NOW.sub(HOUR), MAX)} onChange={() => {}} />,
      );
      const field = await openCell(container, 0);
      await userEvent.fill(field, "now + 3h");
      await expect.poll(() => effectText()).toBe("In progressTo do");
    });

    it("should return to the highlighted reading when the pointer leaves an action", async () => {
      const { container } = await renderThemed(
        <Ranger.Timeline
          value={range(NOW.add(HOUR), NOW.add(HOUR.mult(2)))}
          onChange={() => {}}
        />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Now"));
      await expect.poll(() => effectText()).not.toBeNull();
      await userEvent.unhover(action("Now"));
      // The highlighted reading is the current value, which changes nothing.
      await expect.poll(() => effectText()).toBeNull();
    });

    it("should keep its last content while it collapses out", async () => {
      const { container } = await renderThemed(
        <Ranger.Timeline
          value={range(NOW.add(HOUR), NOW.add(HOUR.mult(2)))}
          onChange={() => {}}
        />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Now"));
      await expect.poll(() => effectText()).not.toBeNull();
      await userEvent.unhover(action("Now"));
      await expect.poll(() => effectText()).toBeNull();
      expect(document.querySelector(EDITOR_EFFECT)?.textContent).toBe(
        "To doIn progress",
      );
    });

    it("should report a cleared end with the value it loses", async () => {
      const end = NOW.add(HOUR.mult(2));
      const { container } = await renderThemed(
        <Ranger.Timeline value={range(NOW.add(HOUR), end)} onChange={() => {}} />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Unschedule"));
      await expect.poll(() => effectText()).toMatch(/^Clears end\s*was /);
    });

    it("should commit on an outside click while it is visible", async () => {
      const onChange = vi.fn();
      const { container, getByTestId } = await renderThemed(
        <>
          <Ranger.Timeline value={range(NOW.sub(HOUR), MAX)} onChange={onChange} />
          <div data-testid="outside" style={{ marginTop: 600, height: 20 }} />
        </>,
      );
      const field = await openCell(container, 0);
      await userEvent.fill(field, "now + 3h");
      await expect.poll(() => effectText()).not.toBeNull();
      await userEvent.click(getByTestId("outside"));
      expect(onChange).toHaveBeenCalledOnce();
    });

    it("should drop digits below the row's resolution", async () => {
      // A range over a day long reads to the minute.
      const start = NOW.add(HOUR);
      const end = NOW.add(DAY.mult(2)).add(TimeSpan.microseconds(1_234_567));
      const { container } = await renderThemed(
        <Ranger.Timeline value={range(start, end)} onChange={() => {}} />,
      );
      await openCell(container, 0);
      await userEvent.hover(action("Unschedule"));
      await expect
        .poll(() => effectText())
        .toMatch(/^Clears end\s*was .+ \d{2}:\d{2}$/);
    });
  });

  describe("stage menu", () => {
    it("should say what a hovered transition would clear", async () => {
      await renderThemed(
        <Ranger.Timeline
          value={range(NOW.sub(HOUR.mult(2)), NOW.sub(HOUR))}
          onChange={() => {}}
        />,
      );
      await page.getByText("Completed").click();
      await userEvent.hover(action("Reopen"));
      await expect
        .poll(() => effectText(STAGE_EFFECT))
        .toMatch(/^CompletedIn progressClears endwas /);
    });

    it("should show no effect until a transition is hovered", async () => {
      await renderThemed(
        <Ranger.Timeline
          value={range(NOW.sub(HOUR.mult(2)), NOW.sub(HOUR))}
          onChange={() => {}}
        />,
      );
      await page.getByText("Completed").click();
      await expect.element(action("Reopen")).toBeVisible();
      expect(effectText(STAGE_EFFECT)).toBeNull();
    });
  });

  describe("formatting", () => {
    // One millisecond past a whole second. A float64 rounds it down by 64 ns, to just
    // before the millisecond.
    const SECOND = TimeSpan.SECOND.valueOf();
    const EXACT = new TimeStamp(
      (NOW.valueOf() / SECOND) * SECOND + TimeSpan.MILLISECOND.valueOf(),
    );

    it("should show every nanosecond of a moved end", async () => {
      const { container } = await renderThemed(
        <Ranger.TimelineEffect
          changes={[{ kind: "moved", bound: "end", before: NOW, after: EXACT }]}
          resolution={TimeSpan.MILLISECOND}
        />,
      );
      expect(container.textContent).toContain(".001");
    });

    it("should drop digits below a crude resolution", async () => {
      const { container } = await renderThemed(
        <Ranger.TimelineEffect
          changes={[{ kind: "moved", bound: "end", before: NOW, after: EXACT }]}
          resolution={SECOND}
        />,
      );
      expect(container.textContent).toMatch(/^Moves end to /);
      expect(container.textContent).not.toContain(".001");
    });

    it("should show every nanosecond of a cleared end", async () => {
      const { container } = await renderThemed(
        <Ranger.TimelineEffect
          changes={[{ kind: "cleared", bound: "end", before: EXACT, after: MAX }]}
          resolution={TimeSpan.MILLISECOND}
        />,
      );
      expect(container.textContent).toContain(".001");
    });
  });
});
