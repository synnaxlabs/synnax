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
import { describe, expect, it } from "vitest";
import { type Locator, userEvent } from "vitest/browser";

import { Crop } from "@/crop";
import { CSS } from "@/css";
import { renderThemed } from "@/styletest";

const WIDTH = 900;
const HEIGHT = 300;
const OUTPUT_SIDE = 60;
const BANDS = ["#ff0000", "#00ff00", "#0000ff"];

/** Draws three bands of equal width from left to right. */
const createImage = (
  width: number = WIDTH,
  height: number = HEIGHT,
): HTMLCanvasElement => {
  // WebKit on Windows has no OffscreenCanvas.
  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas");
  for (const [i, band] of BANDS.entries()) {
    ctx.fillStyle = band;
    ctx.fillRect((i * width) / BANDS.length, 0, width / BANDS.length, height);
  }
  return canvas;
};

interface Opened {
  stage: HTMLElement;
  stageLocator: Locator;
  frame: DOMRect;
  frameRect: () => DOMRect;
  getByRole: (role: string, options?: { name: string }) => Locator;
  value: () => Crop.Square;
  colorAt: (x: number, y: number) => string;
}

interface OpenOptions {
  image?: HTMLCanvasElement;
  /** The scale that the crop first shows at. */
  scale?: number;
}

const open = async ({
  image = createImage(),
  scale = 1,
}: OpenOptions = {}): Promise<Opened> => {
  let current = Crop.center(image);
  const Controlled = (): ReactElement => {
    const [value, setValue] = useState(current);
    return (
      <Crop.Crop
        image={image}
        value={value}
        onChange={(next) => {
          current = next;
          setValue(next);
        }}
        outputSide={OUTPUT_SIDE}
        label="Picture"
      />
    );
  };
  const { container, getByRole } = await renderThemed(
    <div data-dialog style={{ width: 480, transform: `scale(${scale})` }}>
      <Controlled />
    </div>,
  );
  const stageLocator = getByRole("group", { name: "Picture" });
  const stage = stageLocator.element() as HTMLElement;
  const frameEl = container.querySelector(`.${CSS.BE("crop", "frame")}`);
  const canvas = container.querySelector("canvas");
  if (frameEl == null || canvas == null) throw new Error("the crop drew no frame");
  await expect.poll(() => frameEl.getBoundingClientRect().width).toBeGreaterThan(0);
  const colorAt = (x: number, y: number): string => {
    const ctx = canvas.getContext("2d");
    if (ctx == null) throw new Error("no 2D canvas");
    const b = canvas.getBoundingClientRect();
    const ratio = canvas.width / b.width;
    const [r, g, blue] = ctx.getImageData(
      (x - b.left) * ratio,
      (y - b.top) * ratio,
      1,
      1,
    ).data;
    return `#${[r, g, blue].map((c) => c.toString(16).padStart(2, "0")).join("")}`;
  };
  return {
    stage,
    stageLocator,
    frame: frameEl.getBoundingClientRect(),
    frameRect: () => frameEl.getBoundingClientRect(),
    getByRole: (role, options) => getByRole(role, options),
    value: () => current,
    colorAt,
  };
};

const drag = async (
  { stage, stageLocator, frame }: Opened,
  dx: number,
  dy: number,
): Promise<void> => {
  const b = stage.getBoundingClientRect();
  const x = Math.round(frame.left + frame.width / 2 - b.left);
  const y = Math.round(frame.top + frame.height / 2 - b.top);
  await userEvent.dragAndDrop(stageLocator, stageLocator, {
    sourcePosition: { x, y },
    targetPosition: { x: x + dx, y: y + dy },
  });
};

const wheel = (init: WheelEventInit): WheelEvent =>
  new WheelEvent("wheel", { bubbles: true, cancelable: true, ...init });

const fire = async (el: Element, ...events: Event[]): Promise<void> =>
  await act(async () => {
    for (const e of events) el.dispatchEvent(e);
  });

describe("Crop.Crop", () => {
  it("should draw the square of the image inside the frame", async () => {
    const { frame, colorAt } = await open();
    const y = frame.top + frame.height / 2;
    expect([
      colorAt(frame.left - 4, y),
      colorAt(frame.left + 4, y),
      colorAt(frame.right - 4, y),
      colorAt(frame.right + 4, y),
    ]).toEqual([BANDS[0], BANDS[1], BANDS[1], BANDS[2]]);
  });

  it("should line up with the frame after a dialog scales it in", async () => {
    const { stage, frameRect, colorAt } = await open({ scale: 0.5 });
    const dialog = stage.closest<HTMLElement>("[data-dialog]");
    if (dialog == null) throw new Error("the crop has no dialog");
    dialog.style.transform = "none";
    const { left, right, top, height } = frameRect();
    const y = top + height / 2;
    expect([
      colorAt(left - 4, y),
      colorAt(left + 4, y),
      colorAt(right - 4, y),
      colorAt(right + 4, y),
    ]).toEqual([BANDS[0], BANDS[1], BANDS[1], BANDS[2]]);
  });

  it("should move the image with the pointer", async () => {
    const opened = await open();
    await drag(opened, 50, 0);
    const { x, y, side } = opened.value();
    expect(x).toBeCloseTo(300 - (50 * side) / opened.frame.width, 0);
    expect([y, side]).toEqual([0, 300]);
    const middle = opened.frame.top + opened.frame.height / 2;
    expect(opened.colorAt(opened.frame.left + 40, middle)).toEqual(BANDS[0]);
    expect(opened.colorAt(opened.frame.left + 60, middle)).toEqual(BANDS[1]);
  });

  it("should stop at the edge of the image", async () => {
    const opened = await open();
    await userEvent.click(opened.getByRole("button", { name: "Zoom in" }));
    const { side } = opened.value();
    expect(side).toBeLessThan(300);
    await drag(opened, -100, -100);
    await drag(opened, -100, -100);
    expect(opened.value().y).toBeCloseTo(300 - side);
    await drag(opened, 100, 100);
    await drag(opened, 100, 100);
    expect(opened.value().y).toEqual(0);
  });

  it("should zoom around the pointer and stop the page from doing so", async () => {
    const { stage, frame, value } = await open();
    // Chromium rounds the position of a pointer event to a whole pixel.
    const client = {
      clientX: Math.round(frame.left + frame.width * 0.25),
      clientY: Math.round(frame.top + frame.height * 0.75),
    };
    const at = {
      x: (client.clientX - frame.left) / frame.width,
      y: (client.clientY - frame.top) / frame.height,
    };
    const pointed = (): number[] => {
      const { x, y, side } = value();
      return [x + at.x * side, y + at.y * side];
    };
    const before = pointed();
    const pinch = wheel({ deltaY: -40, ctrlKey: true, ...client });
    await fire(stage, pinch);
    expect(value().side).toBeLessThan(300);
    for (const [i, v] of pointed().entries()) expect(v).toBeCloseTo(before[i]);
    expect(pinch.defaultPrevented).toBe(true);
  });

  it("should add up two wheel events that come before a render", async () => {
    const { stage, value } = await open();
    await fire(stage, wheel({ deltaY: -100 }));
    const zoom = 300 / value().side;
    await fire(stage, wheel({ deltaY: -100 }), wheel({ deltaY: -100 }));
    expect(300 / value().side).toBeCloseTo(zoom ** 3);
  });

  it("should zoom as far for a wheel notch with Ctrl held as without it", async () => {
    const { stage, value } = await open();
    await fire(stage, wheel({ deltaY: -100 }));
    const zoom = 300 / value().side;
    await fire(stage, wheel({ deltaY: -100, ctrlKey: true }));
    expect(300 / value().side).toBeCloseTo(zoom ** 2);
  });

  it("should zoom with a WebKit trackpad pinch", async () => {
    const { stage, frame, value } = await open();
    const center = {
      clientX: frame.left + frame.width / 2,
      clientY: frame.top + frame.height / 2,
    };
    const gesture = (type: string, scale: number): Event =>
      Object.assign(new Event(type, { cancelable: true }), { scale, ...center });
    await fire(
      stage,
      gesture("gesturestart", 1),
      gesture("gesturechange", 1.5),
      gesture("gesturechange", 2),
    );
    expect(value().side).toBeCloseTo(150);
    expect(value().x).toBeCloseTo(375);
  });

  it("should zoom in until the square has the pixels of the output", async () => {
    const { stage, value } = await open();
    await fire(stage, wheel({ deltaY: -5000 }));
    expect(value().side).toBeCloseTo(OUTPUT_SIDE);
    await fire(stage, wheel({ deltaY: 5000 }));
    expect(value().side).toBeCloseTo(300);
  });

  it("should zoom three times into an image smaller than the output", async () => {
    const { stage, value } = await open({ image: createImage(90, 30) });
    await fire(stage, wheel({ deltaY: -5000 }));
    expect(value().side).toBeCloseTo(10);
  });

  it("should not zoom on a sideways swipe", async () => {
    const { stage, value } = await open();
    await fire(stage, wheel({ deltaX: 80, deltaY: -20 }));
    expect(value().side).toEqual(300);
  });

  it("should move and zoom the image with the keys", async () => {
    const { stage, value } = await open();
    act(() => stage.focus());
    await userEvent.keyboard("{Shift>}{ArrowRight}{/Shift}");
    // The image goes right, so the square goes a tenth of its side to the left.
    expect(value()).toEqual({ x: 270, y: 0, side: 300 });
    await userEvent.keyboard("+");
    const { side, y } = value();
    expect(side).toBeLessThan(300);
    await userEvent.keyboard("{ArrowUp}");
    expect(value().y).toBeCloseTo(y + side * 0.01);
    await userEvent.keyboard("-");
    expect(value().side).toBeCloseTo(300);
  });

  it("should zoom with the slider and show the zoom of the wheel on it", async () => {
    const { stage, getByRole, value } = await open();
    const slider = getByRole("slider", { name: "Zoom" });
    await expect.element(slider).toHaveAttribute("aria-valuenow", "0");
    await fire(stage, wheel({ deltaY: -5000 }));
    await expect.element(slider).toHaveAttribute("aria-valuenow", "100");
    await userEvent.click(slider);
    // Halfway along, the zoom is the square root of the full 5 times.
    expect(300 / value().side).toBeCloseTo(Math.sqrt(300 / OUTPUT_SIDE), 1);
    await userEvent.click(getByRole("button", { name: "Zoom out" }));
    await expect.element(slider).toHaveAttribute("aria-valuenow", "40");
  });
});
