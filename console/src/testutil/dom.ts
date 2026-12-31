// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { spyOnSend } from "@synnaxlabs/client/testutil";
import type { xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, onTestFinished, vi } from "vitest";

/**
 * Adds the #root element index.html carries and the notification feed portals into,
 * removing it after each test. Call it inside the describe block that needs it.
 */
export const installPortalRoot = (): void => {
  beforeEach(() => {
    const root = document.createElement("div");
    root.id = "root";
    document.body.appendChild(root);
  });
  afterEach(() => document.getElementById("root")?.remove());
};

/**
 * Waits until the page lists count options. A list of other tests' records renders many
 * options while a search runs, and the accessible role query reads the computed style
 * of each one on every DOM change, which can use most of the wait. So the wait counts
 * by role alone, and the accessible query runs once on the result.
 */
export const awaitOptionCount = async (count: number): Promise<void> => {
  await waitFor(() =>
    expect(screen.getAllByRole("option", { hidden: true })).toHaveLength(count),
  );
  expect(screen.getAllByRole("option")).toHaveLength(count);
};

/**
 * Types term in the search input with the placeholder, and waits until the Core answers
 * the search that client sends and the page lists count options. The list from before
 * the search can also hold count options, and it then shows the records that other
 * tests create.
 */
export const searchList = async (
  client: Synnax,
  placeholder: string,
  term: string,
  count = 1,
): Promise<void> => {
  // A spy that the test installed stays in place for the rest of the test.
  const field = "transport";
  const installed = vi.isMockFunction(client[field].unary.send);
  const send = spyOnSend(client);
  const from = send.mock.calls.length;
  const searches = (): unknown[] =>
    send.mock.calls.flatMap(([, req], i) =>
      i >= from && (req as { searchTerm?: string } | undefined)?.searchTerm === term
        ? [send.mock.results[i].value]
        : [],
    );
  try {
    fireEvent.change(await screen.findByPlaceholderText(placeholder), {
      target: { value: term },
    });
    await waitFor(() => expect(searches()).not.toHaveLength(0));
    await Promise.allSettled(searches());
  } finally {
    if (!installed) send.mockRestore();
  }
  // The list caches the answer after the send settles, and renders it at the next
  // animation frame. Until then it shows the list from before the search.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await new Promise((resolve) => requestAnimationFrame(resolve));
  });
  await awaitOptionCount(count);
};

/**
 * Right-clicks the element with the given text, or the element that find returns, and
 * waits for the context menu to open. Retries with a fresh query: async Flux
 * resolutions (permissions, labels) can replace the target node between lookup and
 * dispatch, detaching the first match.
 */
export const openContextMenu = async (
  target: string | (() => HTMLElement),
): Promise<void> => {
  await waitFor(() => {
    fireEvent.contextMenu(
      typeof target === "string" ? screen.getByText(target) : target(),
    );
    if (document.querySelector(".lyra-menu-context") == null)
      throw new Error("context menu did not open");
  });
};

/**
 * Clicks the menu item that opens the named submenu.
 *
 * @returns the content of the submenu.
 */
export const openSubmenu = async (name: string): Promise<HTMLElement> => {
  fireEvent.click(await screen.findByRole("menuitem", { name }));
  return await screen.findByRole("dialog", { name });
};

/** @returns the x of the middle of the element. */
export const centerOf = (el: Element): number => {
  const { left, width } = el.getBoundingClientRect();
  return left + width / 2;
};

/** @returns the x where the first text of the element starts, past any icon. */
export const textLeftOf = (el: Element): number => {
  const text = document.createTreeWalker(el, NodeFilter.SHOW_TEXT).nextNode();
  assertDefined(text, "no text");
  const range = document.createRange();
  range.selectNodeContents(text);
  return range.getBoundingClientRect().left;
};

/** Expects two positions to be less than one pixel apart. */
export const expectNear = (a: number, b: number): void =>
  expect(Math.abs(a - b)).toBeLessThan(1);

/** @returns the caret that opens the item, or the group of the heading, in place. */
export const getCaret = (el: Element): Element => {
  const caret = (el.closest(".lyra-header-group") ?? el).querySelector(
    ".lyra-caret-disclosure",
  );
  assertDefined(caret, "no caret");
  return caret;
};

const getRules = (item: Element): Element => {
  const rules = item.querySelector(".lyra-tree-rules");
  assertDefined(rules, "no guide lines");
  return rules;
};

/** @returns whether the guide lines of the item show. */
export const guideLinesShown = (item: Element): boolean =>
  getComputedStyle(getRules(item)).opacity === "1";

/** @returns the x of the middle of the first guide line of the item. */
export const guideLineOf = (item: Element): number => {
  const rules = getRules(item);
  const start = document.createElement("span");
  start.style.cssText = "display: block; width: var(--pluto-tree-rule-start)";
  rules.append(start);
  const { right } = start.getBoundingClientRect();
  start.remove();
  return right + 0.5;
};

/** An item of an open menu: its label, and whether it leads with an icon. */
export interface MenuItem {
  label: string;
  icon: boolean;
}

/**
 * Reads the open context menu, or the open submenu named title, as its groups: the
 * items between the dividers that show.
 */
export const readMenu = (title?: string): MenuItem[][] => {
  const surface =
    title == null
      ? document.querySelector<HTMLElement>(".lyra-menu-context")
      : screen.getByRole("dialog", { name: title, hidden: true });
  assertDefined(surface, "no open menu");
  const groups: MenuItem[][] = [[]];
  for (const child of Array.from(surface.children)) {
    if (child.classList.contains("lyra-menu__divider")) {
      if (getComputedStyle(child).display !== "none") groups.push([]);
      continue;
    }
    const item = child.matches('[role="menuitem"]')
      ? child
      : child.querySelector('[role="menuitem"]');
    if (item == null) continue;
    const label = item.cloneNode(true) as Element;
    label.querySelector('[aria-label="shortcut"]')?.remove();
    groups[groups.length - 1].push({
      label: (label.textContent ?? "").trim(),
      icon: item.querySelector(":scope > svg:first-child") != null,
    });
  }
  return groups;
};

/** Reads the labels of the open context menu or submenu, by group. */
export const readMenuLabels = (title?: string): string[][] =>
  readMenu(title).map((group) => group.map(({ label }) => label));

/**
 * Clicks the element with the given text inside an awaited act. Content that suspends
 * inside a synchronous act scope is discarded, so a click that mounts a suspending
 * subtree (a modal, a tab) needs this instead of a bare fireEvent.
 */
export const clickAndSettle = async (text: string): Promise<void> => {
  const el = await screen.findByText(text);
  await act(async () => {
    fireEvent.click(el);
  });
};

/** Queries container for a rendered Pluto icon by its name, or null. */
export const queryIcon = (container: ParentNode, icon: string): Element | null =>
  container.querySelector(`.lyra-icon--${icon}`);

/** Returns the closest button wrapping the given Pluto icon, or null. */
export const queryIconButton = (
  container: ParentNode,
  icon: string,
): HTMLButtonElement | null => queryIcon(container, icon)?.closest("button") ?? null;

/** Returns every button wrapping the given Pluto icon, in document order. */
export const getIconButtons = (
  container: ParentNode,
  icon: string,
): HTMLButtonElement[] =>
  Array.from(container.querySelectorAll(`.lyra-icon--${icon}`)).flatMap((el) => {
    const button = el.closest("button");
    return button == null ? [] : [button];
  });

/** Like queryIconButton, but throws when no button wraps the icon. */
export const getIconButton = (
  container: ParentNode,
  icon: string,
): HTMLButtonElement => {
  const button = queryIconButton(container, icon);
  if (button == null) throw new Error(`no button wrapping icon ${icon}`);
  return button;
};

/** Like getIconButton, but waits for the button to appear. */
export const findIconButton = async (
  container: ParentNode,
  icon: string,
): Promise<HTMLButtonElement> => await waitFor(() => getIconButton(container, icon));

/** Queries container for the given selector, throwing when nothing matches. */
export const getBySelector = <E extends Element = Element>(
  container: ParentNode,
  selector: string,
): E => {
  const el = container.querySelector<E>(selector);
  if (el == null) throw new Error(`no element matches selector ${selector}`);
  return el;
};

/** Finds the Pluto input item element labeled with labelText in the document. */
export const getInputItem = (labelText: string): HTMLElement => {
  const item = screen.getByText(labelText).closest<HTMLElement>(".lyra-input__item");
  if (item == null) throw new Error(`no input item wraps label ${labelText}`);
  return item;
};

/** Opens the closed section of a form whose title is the text. */
export const openSection = async (title: string): Promise<void> => {
  const name = new RegExp(`^${title}`);
  fireEvent.click(await screen.findByRole("button", { name, expanded: false }));
};

/** The bounds of the box that the user sees around a text input. */
export const getInputBounds = (input: HTMLElement): DOMRect => {
  const box = input.closest(".lyra-input");
  if (box == null) throw new Error("no box around the input");
  return box.getBoundingClientRect();
};

/**
 * Finds the input element of the Pluto input item labeled with labelText. Pluto input
 * labels are sibling elements, so role/label queries cannot reach the input.
 */
export const getLabeledInput = (labelText: string): HTMLInputElement =>
  getBySelector<HTMLInputElement>(getInputItem(labelText), "input");

/** @returns the status that the border of a labeled input shows, if any. */
export const getFieldStatus = (labelText: string): "error" | "warning" | undefined => {
  const { classList } = getBySelector(getInputItem(labelText), ".lyra-input");
  return (["error", "warning"] as const).find((variant) =>
    classList.contains(`lyra--status-${variant}`),
  );
};

/**
 * Waits for a labeled input to show variant on its border, and expects the help text
 * under it to read message.
 */
export const expectFieldStatus = async (
  labelText: string,
  variant: "error" | "warning",
  message: string,
): Promise<void> => {
  await waitFor(() => expect(getFieldStatus(labelText)).toBe(variant));
  const help = getBySelector(getInputItem(labelText), ".lyra-input-help-text");
  expect(help.textContent).toBe(message);
};

/**
 * Hides the name of a collapsible select trigger, as a narrow layout does. jsdom
 * applies no stylesheets, so the trigger otherwise always fits its name.
 */
export const collapseSelectTrigger = (trigger: HTMLElement): void => {
  getBySelector<HTMLElement>(trigger, ".lyra-select__label").style.display = "none";
};

/**
 * Waits for the live dialog trigger of the mounted select whose current value renders
 * as text. Select triggers expose no accessible name, so this matches on the whole
 * shown value: "rig" does not match a trigger that shows "sift_x8rigo". A preview
 * trigger opens nothing and so carries no popup, which also keeps it out of this query:
 * one holding no value renders the literal word "None", colliding with a real
 * selection of the same name while the form waits on its permission query.
 */
export const findDialogTriggerByText = async (text: string): Promise<HTMLElement> =>
  await waitFor(() => {
    const match = screen
      .getAllByRole("button")
      .find(
        (b) =>
          b.getAttribute("aria-haspopup") === "dialog" &&
          within(b).queryAllByText(text).length > 0,
      );
    if (match == null) throw new Error(`dialog trigger showing "${text}" not found`);
    return match;
  });

/**
 * Reports whether a Pluto element is rendered in its disabled state. Pluto marks
 * disabled buttons with a class rather than the disabled attribute.
 */
export const isPlutoDisabled = (el: Element): boolean =>
  el.classList.contains("lyra--disabled");

/**
 * Finds the input nested inside the Pluto input item with the given label text,
 * preferring an exact label match over a substring one.
 */
export const getInputByItemLabel = (
  container: ParentNode,
  label: string,
): HTMLInputElement => {
  const items = Array.from(
    container.querySelectorAll<HTMLElement>(".lyra-input__item"),
  );
  const labelOf = (el: HTMLElement): string =>
    el.querySelector("label")?.textContent?.trim() ?? "";
  const item =
    items.find((el) => labelOf(el) === label) ??
    items.find((el) => labelOf(el).includes(label));
  const input = item?.querySelector("input");
  if (input == null) throw new Error(`no input in item labeled ${label}`);
  return input;
};

/** A handle on the Pluto input table inside an input item. */
export interface InputTable {
  /** The button that appends a row. */
  add: HTMLButtonElement;
  /** The body rows, top to bottom. */
  rows: HTMLElement[];
  /** The numeric input of the given row and column. */
  cell: (row: number, col?: number) => HTMLInputElement;
}

/** Finds the Pluto input table inside the input item labeled with labelText. */
export const getInputTable = (labelText: string): InputTable => {
  const table = getBySelector<HTMLElement>(
    getInputItem(labelText),
    ".lyra-input__table",
  );
  const rows = Array.from(table.querySelectorAll<HTMLElement>("tbody tr"));
  return {
    add: getIconButton(table, "add"),
    rows,
    cell: (row, col = 0) =>
      within(rows[row]).getAllByRole<HTMLInputElement>("textbox")[col],
  };
};

/**
 * Finds the checkbox input of the Pluto switch field labeled with labelText. Pluto
 * switch labels are sibling elements, so role/label queries cannot reach the input.
 */
export const getSwitchInput = (labelText: string): HTMLInputElement =>
  getBySelector<HTMLInputElement>(getInputItem(labelText), "input[type='checkbox']");

/** Reports whether the select button showing `label` is currently selected. */
export const isSelectButtonSelected = (label: string): boolean => {
  const el = screen.getByText(label).closest("button");
  if (el == null) throw new Error(`select button "${label}" not found`);
  return el.getAttribute("aria-pressed") === "true";
};

/**
 * Drags one element onto another, with one DataTransfer carried through the drag.
 * @param at - The point in the window where the drag goes over and drops.
 */
export const dragOnto = (from: HTMLElement, to: HTMLElement, at?: xy.XY): void => {
  const dataTransfer = new DataTransfer();
  const over = { dataTransfer, clientX: at?.x, clientY: at?.y };
  fireEvent.dragStart(from, { dataTransfer });
  fireEvent.dragOver(to, over);
  fireEvent.drop(to, over);
  fireEvent.dragEnd(from, { dataTransfer });
};

/** A drag on the handle of a number input, which {@link dragHandle} starts. */
export interface HandleDrag {
  /** Moves the pointer to dx right of the press. */
  move: (dx: number) => void;
  release: () => void;
}

/**
 * Presses the drag handle of a number input and moves the pointer dx to the right. Each
 * pointer event carries altKey.
 */
export const dragHandle = (
  input: HTMLElement,
  dx: number,
  { altKey = false } = {},
): HandleDrag => {
  const handle = input
    .closest(".lyra-input__container")
    ?.querySelector<HTMLElement>(".lyra-input__drag-btn");
  assertDefined(handle, "no drag handle on the input");
  const at = (x: number) => ({
    pointerId: 1,
    button: 0,
    isPrimary: true,
    clientX: x,
    clientY: 0,
    altKey,
  });
  let x = dx;
  fireEvent.pointerDown(handle, at(0));
  fireEvent.pointerMove(handle, at(x));
  return {
    move: (next) => {
      x = next;
      fireEvent.pointerMove(handle, at(x));
    },
    release: () => fireEvent.pointerUp(handle, at(x)),
  };
};

/**
 * Makes each canvas transfer to an offscreen canvas that gives no WebGL context, the
 * way a machine without a GPU does. Call it inside the describe block that needs it.
 */
export const installMissingGPU = (): void => {
  beforeEach(() => {
    Object.defineProperty(HTMLCanvasElement.prototype, "transferControlToOffscreen", {
      configurable: true,
      value: () => ({ getContext: () => null }),
    });
  });
  afterEach(() => {
    Reflect.deleteProperty(HTMLCanvasElement.prototype, "transferControlToOffscreen");
  });
};

/**
 * Sizes the page until the spec ends. The default page is narrower than a dialog, so a
 * dialog there is always as wide as the page. Call it only in a browser spec.
 */
export const resizePage = async (width: number, height: number): Promise<void> => {
  // jsdom specs import this file too, and vitest/browser loads only in a browser.
  const { page, server } = await import("vitest/browser");
  const initial = server.config.browser.viewport;
  onTestFinished(async () => await page.viewport(initial.width, initial.height));
  await page.viewport(width, height);
};
