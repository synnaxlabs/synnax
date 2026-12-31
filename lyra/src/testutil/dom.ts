// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { createEvent, fireEvent } from "@testing-library/react";
import { type Mock, vi } from "vitest";
import type { Locator } from "vitest/browser";

/** Fires a drag event of the given type at the given cursor position on target. */
export const fireDragEvent = (
  target: Element,
  type: "dragOver" | "drop",
  cursor: xy.XY,
): void => {
  fireEvent[type](target, {
    clientX: cursor.x,
    clientY: cursor.y,
    screenX: cursor.x,
    screenY: cursor.y,
  });
};

/**
 * Clicks the target once it is in the document. The click runs in the page. A
 * Playwright click waits on the Vitest server, which a busy machine can hold for the
 * whole spec timeout. Use it in a browser spec that checks what a click does, not how a
 * real pointer reaches the element.
 */
export const clickInPage = async (target: Locator | Element): Promise<void> => {
  fireEvent.click(target instanceof Element ? target : await target.findElement());
};

/**
 * Focuses the input once it is in the document and sets its value, in the page as
 * {@link clickInPage} clicks.
 */
export const fillInPage = async (
  target: Locator | HTMLElement,
  value: string,
): Promise<void> => {
  const el = target instanceof HTMLElement ? target : await target.findElement();
  el.focus();
  fireEvent.change(el, { target: { value } });
};

/**
 * Focuses the target once it is in the document and presses the key on it, in the page
 * as {@link clickInPage} clicks.
 * @param key - The key as `KeyboardEvent.key` names it, such as "Enter".
 */
export const pressInPage = async (
  target: Locator | HTMLElement,
  key: string,
): Promise<void> => {
  const el = target instanceof HTMLElement ? target : await target.findElement();
  el.focus();
  fireEvent.keyDown(el, { key });
  fireEvent.keyUp(el, { key });
};

/**
 * Fires a pointer down event at the given cursor position on target. jsdom has no
 * PointerEvent, so testing-library falls back to a plain Event and the coordinates in
 * the init are lost; they are defined on the event instead.
 */
export const firePointerDown = (target: Element, cursor: xy.XY): void => {
  const event = createEvent.pointerDown(target);
  Object.defineProperties(event, {
    clientX: { value: cursor.x },
    clientY: { value: cursor.y },
    screenX: { value: cursor.x },
    screenY: { value: cursor.y },
  });
  fireEvent(target, event);
};

/**
 * Gives every element a fixed box in jsdom, which otherwise reports zero for all of
 * them. A virtualized list measures its scroll container this way, so without it no
 * item is ever inside the window.
 */
export const mockGeometry = (width: number, height: number): void => {
  Element.prototype.getBoundingClientRect = mockBoundingClientRect(0, 0, width, height);
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get: () => height,
  });
  Object.defineProperty(HTMLElement.prototype, "offsetWidth", {
    configurable: true,
    get: () => width,
  });
  Object.defineProperty(Element.prototype, "clientHeight", {
    configurable: true,
    get: () => height,
  });
  Object.defineProperty(Element.prototype, "clientWidth", {
    configurable: true,
    get: () => width,
  });
};

/** @returns the rect of a box at left and top, width wide and height tall. */
export const createRect = (
  left: number,
  top: number,
  width: number,
  height: number,
): DOMRect => ({
  left,
  top,
  width,
  height,
  right: left + width,
  bottom: top + height,
  x: left,
  y: top,
  toJSON: () => ({}),
});

export const mockBoundingClientRect = (
  top: number,
  left: number,
  width: number,
  height: number,
): Mock<typeof HTMLElement.prototype.getBoundingClientRect> =>
  vi.fn().mockReturnValue({
    top,
    left,
    width,
    height,
    bottom: top + height,
    right: left + width,
    x: 0,
    y: 0,
    toJSON: () => "",
  });

/** Makes innerText read and write the text content, as jsdom has no innerText. */
export const installInnerText = (): void => {
  Object.defineProperty(HTMLElement.prototype, "innerText", {
    configurable: true,
    get(this: HTMLElement) {
      return this.textContent;
    },
    set(this: HTMLElement, text: string) {
      this.textContent = text;
    },
  });
};
