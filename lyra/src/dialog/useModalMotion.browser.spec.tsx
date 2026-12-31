// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useState } from "react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { commands, page } from "vitest/browser";

import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Modal } from "@/modal";
import { renderThemed, withMotion, withMotionAsync } from "@/styletest";

const LINE = { height: 40, flexShrink: 0 };
const TALL = 3000;

const Line = ({ name }: { name: string }): ReactElement => (
  <div data-testid={name} style={LINE}>
    {name}
  </div>
);

const Expanding = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Line name="added" />}
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

const Nested = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <div data-testid="group" style={{ flexShrink: 0 }}>
          <button style={{ ...LINE, display: "block" }} onClick={() => setOpen(!open)}>
            Toggle
          </button>
          {open && <Line name="added" />}
        </div>
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

const First = ({ onNext }: { onNext: () => void }): ReactElement => (
  <Modal.Frame>
    <Modal.Body justify="start">
      <button style={LINE} onClick={onNext}>
        Next
      </button>
      <Line name="first" />
    </Modal.Body>
  </Modal.Frame>
);

const Second = ({ height }: { height: number }): ReactElement => (
  <Modal.Frame>
    <Modal.Body justify="start">
      <div data-testid="second" style={{ height, flexShrink: 0 }} />
    </Modal.Body>
  </Modal.Frame>
);

const Steps = ({ height }: { height: number }): ReactElement => {
  const [next, setNext] = useState(false);
  return next ? <Second height={height} /> : <First onNext={() => setNext(true)} />;
};

/** Pauses each motion at its start, so a spec can read any moment of it. */
const holdMotion = (): (() => Animation[]) => {
  // eslint-disable-next-line @typescript-eslint/unbound-method -- has its element
  const { animate } = Element.prototype;
  const moves: Animation[] = [];
  const spy = vi.spyOn(Element.prototype, "animate").mockImplementation(function (
    this: Element,
    ...args
  ) {
    const move = animate.apply(this, args);
    move.pause();
    moves.push(move);
    return move;
  });
  onTestFinished(() => spy.mockRestore());
  return () => moves.filter(({ playState }) => playState === "paused");
};

const seek = (moves: Animation[], share: number): void =>
  moves.forEach((move) => {
    const { duration } = move.effect!.getTiming();
    move.currentTime = Number(duration) * share;
  });

const surfaceOf = (): HTMLElement => {
  const surface = document.querySelector<HTMLElement>(`.${CSS.BE("dialog", "dialog")}`);
  assert(surface != null);
  return surface;
};

const topOf = (name: string): number =>
  page.getByTestId(name).element().getBoundingClientRect().top;

const heightOf = (): number => surfaceOf().getBoundingClientRect().height;

/** Opens a modal, waits until it entered, and calls fn with the motions it starts. */
const withModal = async (
  content: ReactElement,
  fn: (moves: () => Animation[]) => Promise<void>,
): Promise<void> => {
  await renderThemed(
    <Dialog.Frame variant="modal" visible>
      {content}
    </Dialog.Frame>,
  );
  await withMotionAsync(async () => {
    const entrance = surfaceOf().getAnimations();
    await Promise.all(entrance.map(async (move) => await move.finished));
    await fn(holdMotion());
  });
};

const click = async (name: string): Promise<void> =>
  await page.getByRole("button", { name }).click();

describe("useModalMotion", () => {
  it("should move the bottom edge and the lines below a change together", async () => {
    await withModal(<Expanding />, async (moves) => {
      const before = { height: heightOf(), below: topOf("below") };
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      const durations = moves().map(({ effect }) => effect!.getTiming().duration);
      expect(new Set(durations).size).toBe(1);
      expect(heightOf()).toBeCloseTo(before.height, 0);
      expect(topOf("below")).toBeCloseTo(before.below, 0);
      seek(moves(), 0.5);
      const middle = { height: heightOf(), below: topOf("below") };
      seek(moves(), 0.999);
      const after = { height: heightOf(), below: topOf("below") };
      expect(after.height).toBeGreaterThan(before.height + LINE.height);
      expect(middle.height).toBeGreaterThan(before.height);
      expect(middle.height).toBeLessThan(after.height);
      // The edge and the line keep their distance the whole way.
      const distance = before.height - before.below;
      expect(middle.height - middle.below).toBeCloseTo(distance, 0);
      expect(after.height - after.below).toBeCloseTo(distance, 0);
    });
  });

  it.each([
    ["a new line", <Expanding key="expanding" />],
    ["a line that gets taller", <Nested key="nested" />],
  ])("should uncover %s as the line below it moves", async (_, content) => {
    await withModal(content, async (moves) => {
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      const isShown = (): boolean => {
        const added = page.getByTestId("added").element();
        const { left, top, height } = added.getBoundingClientRect();
        return document.elementsFromPoint(left + 4, top + height / 2).includes(added);
      };
      expect(isShown()).toBe(false);
      seek(moves(), 0.999);
      expect(isShown()).toBe(true);
    });
  });

  it("should start from what shows when a change comes in the middle of one", async () => {
    await withModal(<Expanding />, async (moves) => {
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      const opening = moves();
      seek(opening, 0.5);
      const middle = { height: heightOf(), below: topOf("below") };
      await click("Toggle");
      await expect
        .poll(() => moves().some((move) => !opening.includes(move)))
        .toBe(true);
      expect(heightOf()).toBeCloseTo(middle.height, 0);
      expect(topOf("below")).toBeCloseTo(middle.below, 0);
    });
  });

  it("should change size at once when the user reduces motion", async () => {
    await commands.emulateReducedMotion(true);
    onTestFinished(() => commands.emulateReducedMotion(false));
    await withModal(<Expanding />, async (moves) => {
      const before = heightOf();
      await click("Toggle");
      await expect.element(page.getByTestId("added")).toBeVisible();
      expect(heightOf()).toBeGreaterThan(before + LINE.height);
      expect(moves()).toHaveLength(0);
    });
  });

  describe("a modal that replaces another one", () => {
    it("should not enter again, and move only its bottom edge", async () => {
      await withModal(<Steps height={200} />, async (moves) => {
        const before = surfaceOf().getBoundingClientRect();
        await click("Next");
        await expect.element(page.getByTestId("second")).toBeVisible();
        const surface = surfaceOf();
        expect(getComputedStyle(surface).animationName).toBe("none");
        const start = surface.getBoundingClientRect();
        expect(start.top).toBeCloseTo(before.top, 0);
        expect(start.height).toBeCloseTo(before.height, 0);
        seek(moves(), 0.999);
        const end = surface.getBoundingClientRect();
        expect(end.top).toBeCloseTo(before.top, 0);
        expect(end.height).toBeGreaterThan(before.height);
      });
    });

    it("should take a higher top when it does not fit at the old one", async () => {
      await withModal(<Steps height={TALL} />, async () => {
        const before = surfaceOf().getBoundingClientRect().top;
        await click("Next");
        await expect.element(page.getByTestId("second")).toBeVisible();
        expect(surfaceOf().getBoundingClientRect().top).toBeLessThan(before);
      });
    });

    it("should enter as usual when the first one closed before", async () => {
      const Frame = ({ visible }: { visible: boolean }): ReactElement => (
        <Dialog.Frame variant="modal" visible={visible}>
          <Expanding />
        </Dialog.Frame>
      );
      const { rerender } = await renderThemed(<Frame visible />);
      await rerender(<Frame visible={false} />);
      await rerender(<Frame visible />);
      const name = withMotion(() => getComputedStyle(surfaceOf()).animationName);
      expect(name).not.toBe("none");
    });
  });
});
