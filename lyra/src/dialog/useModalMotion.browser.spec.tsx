// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { type ReactElement, useState } from "react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { commands, page } from "vitest/browser";

import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Form } from "@/form";
import { Modal } from "@/modal";
import { computed, renderThemed, withMotion, withMotionAsync } from "@/styletest";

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

const Sectioned = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <Form.Sections>
          <Form.Section title="Section">
            <button style={LINE} onClick={() => setOpen(!open)}>
              Toggle
            </button>
            {open && <Line name="added" />}
            <Line name="below" />
          </Form.Section>
        </Form.Sections>
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A line whose content loads after it shows. */
const Loading = (): ReactElement => {
  const [loaded, setLoaded] = useState(false);
  return (
    <div data-testid="added" style={LINE}>
      <button onClick={() => setLoaded(true)}>Load</button>
      {loaded && <span>Loaded</span>}
    </div>
  );
};

interface ExpandingLoadingProps {
  /** Puts a second new line under the one that loads. */
  pair?: boolean;
}

const ExpandingLoading = ({ pair = false }: ExpandingLoadingProps): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Loading />}
        {open && pair && <Line name="second" />}
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A modal of one height, with room around its lines. */
const Roomy = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame style={{ height: 500 }}>
      <Modal.Body grow>
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Line name="added" />}
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A modal of one height, with a line that a style makes taller. */
const Growing = ({ added }: { added: boolean }): ReactElement => {
  const [open, setOpen] = useState(!added);
  const [tall, setTall] = useState(false);
  const [marked, setMarked] = useState(false);
  return (
    <Modal.Frame style={{ height: 500 }}>
      <Modal.Body justify="start">
        {open && <div style={{ ...LINE, height: tall ? 120 : 40 }} />}
        <button style={LINE} onClick={() => setOpen(true)}>
          Add
        </button>
        <button style={LINE} onClick={() => setTall(true)}>
          Grow
        </button>
        <button style={LINE} onClick={() => setMarked(true)}>
          Mark
          {marked && <span data-testid="mark" />}
        </button>
      </Modal.Body>
    </Modal.Frame>
  );
};

/** Adds a line above its button, and a line under it. */
const Around = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        {open && <Line name="above" />}
        <button data-testid="toggle" style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Line name="added" />}
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A modal whose content has a height transition of its own, as a list has. */
const Transitioning = (): ReactElement => {
  const [open, setOpen] = useState(false);
  const [marked, setMarked] = useState(false);
  return (
    <Modal.Frame>
      <button onClick={() => setOpen(true)}>Open</button>
      <button onClick={() => setMarked(true)}>
        Mark
        {marked && <span data-testid="mark" />}
      </button>
      <div style={{ height: open ? 400 : 100, transition: "height 100s" }} />
    </Modal.Frame>
  );
};

/** A line whose text wraps onto more lines, with no new element. */
const Wrapping = (): ReactElement => {
  const [long, setLong] = useState(false);
  return (
    <Modal.Frame style={{ width: 300 }}>
      <Modal.Body justify="start">
        <button style={LINE} onClick={() => setLong(true)}>
          Lengthen
        </button>
        <p style={{ flexShrink: 0 }}>{long ? "Long ".repeat(100) : "Short"}</p>
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A modal that fills the window and scrolls. */
const Scrolling = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <div style={{ height: TALL, flexShrink: 0 }} />
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Line name="added" />}
        <Line name="below" />
      </Modal.Body>
    </Modal.Frame>
  );
};

/** A step that sits higher than a short modal does on its own. */
const First = ({ onNext }: { onNext: () => void }): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame fullHeight={window.innerHeight * 0.8}>
      <Modal.Body justify="start">
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <Line name="added" />}
        <button style={LINE} onClick={onNext}>
          Next
        </button>
      </Modal.Body>
    </Modal.Frame>
  );
};

const Second = ({ height }: { height: number }): ReactElement => (
  <Modal.Frame>
    <Modal.Body justify="start">
      <div data-testid="second" style={{ height, flexShrink: 0 }} />
    </Modal.Body>
  </Modal.Frame>
);

/** A modal that grows until it fills the window and scrolls. */
const Overflowing = (): ReactElement => {
  const [open, setOpen] = useState(false);
  return (
    <Modal.Frame>
      <Modal.Body justify="start">
        <button style={LINE} onClick={() => setOpen(!open)}>
          Toggle
        </button>
        {open && <div style={{ height: TALL, flexShrink: 0 }} />}
      </Modal.Body>
    </Modal.Frame>
  );
};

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

const seek = (moves: Animation[], share: number): void => {
  for (const move of moves) {
    const { duration } = move.effect!.getTiming();
    move.currentTime = Number(duration) * share;
  }
};

const surfaceOf = (): HTMLElement => {
  const surface = document.querySelector<HTMLElement>(`.${CSS.BE("dialog", "dialog")}`);
  assert(surface != null);
  return surface;
};

const topOf = (name: string): number =>
  page.getByTestId(name).element().getBoundingClientRect().top;

const heightOf = (): number => surfaceOf().getBoundingClientRect().height;

const bodyOf = (): HTMLElement => {
  const body = document.querySelector<HTMLElement>(`.${CSS.BE("modal", "body")}`);
  assert(body != null);
  return body;
};

/** Whether the middle of the added line draws, or the line below it covers it. */
const isAddedShown = (): boolean => {
  const added = page.getByTestId("added").element();
  const { left, top, height } = added.getBoundingClientRect();
  return document.elementsFromPoint(left + 4, top + height / 2).includes(added);
};

/** Clicks a button that a moving line can cover. */
const clickCovered = (name: string): void =>
  void page
    .getByRole("button", { name })
    .element()
    .dispatchEvent(new MouseEvent("click", { bubbles: true }));

/**
 * Colors the bar as the Console does (console/src/app/App.css): unlayered, and only
 * under the pointer or the focus.
 */
const colorBar = (): void => {
  const style = document.createElement("style");
  style.textContent = `
    * { --pluto-scrollbar-thumb: transparent; }
    *:hover, *:focus-within { --pluto-scrollbar-thumb: red; }
  `;
  document.head.append(style);
  onTestFinished(() => style.remove());
};

const barColor = (): string => computed(bodyOf(), "--pluto-scrollbar-thumb");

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
    ["a new line of a section", <Sectioned key="sectioned" />],
  ])("should uncover %s as the line below it moves", async (_, content) => {
    await withModal(content, async (moves) => {
      const below = topOf("below");
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      expect(topOf("below")).toBeCloseTo(below, 0);
      expect(isAddedShown()).toBe(false);
      seek(moves(), 0.999);
      expect(isAddedShown()).toBe(true);
    });
  });

  it("should move a new line with the line above it", async () => {
    await withModal(<Around />, async (moves) => {
      const before = topOf("toggle");
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      expect(topOf("toggle")).toBeCloseTo(before, 0);
      const distance = topOf("added") - topOf("toggle");
      seek(moves(), 0.999);
      expect(topOf("toggle")).toBeGreaterThan(before);
      expect(topOf("added") - topOf("toggle")).toBeCloseTo(distance, 0);
    });
  });

  it.each([
    { lines: "one new line", pair: false },
    { lines: "the first of two new lines", pair: true },
  ])(
    "should keep $lines covered when its content loads during the motion",
    async ({ pair }) => {
      await withModal(<ExpandingLoading pair={pair} />, async (moves) => {
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(1);
        const opening = moves();
        seek(opening, 0.1);
        clickCovered("Load");
        await expect
          .poll(() => moves().some((move) => !opening.includes(move)))
          .toBe(true);
        expect(isAddedShown()).toBe(false);
      });
    },
  );

  it("should move the lines of a modal that does not change size", async () => {
    await withModal(<Roomy />, async (moves) => {
      const before = topOf("below");
      await click("Toggle");
      await expect.poll(() => moves().length).toBeGreaterThan(0);
      expect(topOf("below")).toBeCloseTo(before, 0);
      seek(moves(), 1);
      const after = topOf("below");
      for (const move of moves()) move.cancel();
      expect(topOf("below")).toBeCloseTo(after, 0);
    });
  });

  it.each([
    ["a line", false],
    ["a new line", true],
  ])("should start from where a line is after a style grew %s", async (_, added) => {
    await withModal(<Growing added={added} />, async (moves) => {
      if (added) {
        await click("Add");
        await expect.poll(() => moves().length).toBeGreaterThan(0);
        for (const move of moves()) move.finish();
        await scheduler.nextFrame();
      }
      const button = page.getByRole("button", { name: "Mark" }).element();
      const before = button.getBoundingClientRect().top;
      await click("Grow");
      await expect
        .poll(() => button.getBoundingClientRect().top)
        .toBeGreaterThan(before);
      await scheduler.nextFrame();
      await click("Mark");
      await expect.element(page.getByTestId("mark")).toBeInTheDocument();
      expect(moves()).toHaveLength(0);
    });
  });

  it("should leave the bottom edge to content that has a transition", async () => {
    await withModal(<Transitioning />, async (moves) => {
      await click("Open");
      const transition = mustAt(surfaceOf().getAnimations({ subtree: true }), 0);
      transition.pause();
      transition.currentTime = 50_000;
      clickCovered("Mark");
      await expect.element(page.getByTestId("mark")).toBeInTheDocument();
      expect(moves()).toHaveLength(0);
    });
  });

  it("should move the bottom edge when a text wraps", async () => {
    await withModal(<Wrapping />, async (moves) => {
      const before = { height: heightOf(), below: topOf("below") };
      await click("Lengthen");
      await expect.poll(() => moves().length).toBeGreaterThan(1);
      expect(heightOf()).toBeCloseTo(before.height, 0);
      expect(topOf("below")).toBeCloseTo(before.below, 0);
    });
  });

  describe("scroll", () => {
    it("should start each line from where it shows in a body that scrolled", async () => {
      await withModal(<Scrolling />, async (moves) => {
        bodyOf().scrollTop = TALL;
        await scheduler.nextFrame();
        const before = topOf("below");
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(0);
        expect(topOf("below")).toBeCloseTo(before, 0);
      });
    });

    it("should hide the bar of a body that overflows only while it moves", async () => {
      colorBar();
      await withModal(<Expanding />, async (moves) => {
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(1);
        expect(bodyOf().scrollHeight).toBeGreaterThan(bodyOf().clientHeight);
        expect(barColor()).toBe("transparent");
        for (const move of moves()) move.finish();
        await expect.poll(barColor).toBe("red");
      });
    });

    it("should keep the bar of a body that scrolls", async () => {
      colorBar();
      await withModal(<Scrolling />, async (moves) => {
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(0);
        expect(barColor()).toBe("red");
      });
    });

    it("should keep the bar of a body that starts to scroll", async () => {
      colorBar();
      await withModal(<Overflowing />, async (moves) => {
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(0);
        expect(barColor()).toBe("red");
      });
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

    it("should start from what shows when the first one is in a motion", async () => {
      await withModal(<Steps height={400} />, async (moves) => {
        await click("Toggle");
        await expect.poll(() => moves().length).toBeGreaterThan(1);
        seek(moves(), 0.5);
        const before = surfaceOf().getBoundingClientRect();
        clickCovered("Next");
        await expect.element(page.getByTestId("second")).toBeInTheDocument();
        const start = surfaceOf().getBoundingClientRect();
        expect(start.top).toBeCloseTo(before.top, 0);
        expect(start.height).toBeCloseTo(before.height, 0);
      });
    });

    it("should keep its top when the window changes size", async () => {
      const { innerWidth, innerHeight } = window;
      onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
      await withModal(<Steps height={200} />, async () => {
        const before = surfaceOf().getBoundingClientRect().top;
        await click("Next");
        await expect.element(page.getByTestId("second")).toBeVisible();
        const resized = new Promise((resolve) =>
          window.addEventListener("resize", resolve, { once: true }),
        );
        await page.viewport(innerWidth, innerHeight + 40);
        await resized;
        expect(surfaceOf().getBoundingClientRect().top).toBeCloseTo(before, 0);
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
        <Dialog.Frame variant="modal" visible={visible} onVisibleChange={vi.fn()}>
          <Expanding />
        </Dialog.Frame>
      );
      const { rerender } = await renderThemed(<Frame visible />);
      await rerender(<Frame visible={false} />);
      expect(document.querySelector("dialog")).toBeNull();
      await rerender(<Frame visible />);
      const name = withMotion(() => getComputedStyle(surfaceOf()).animationName);
      expect(name).not.toBe("none");
    });
  });
});
