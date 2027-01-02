// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { math } from "@synnaxlabs/x";
import { type RefCallback, useState } from "react";

import { CSS } from "@/platform/css";

// The most of a long name, in rem, that keeps room from labels that need it.
const NAME_CAP = 38;

const width = (el: Element | null): number =>
  el == null ? 0 : parseFloat(getComputedStyle(el).width) || 0;

const part = (item: Element, name: string): Element | null =>
  item.querySelector(`:scope > .${CSS.BE("range-item", name)}`);

const ITEM = `.${CSS.B("range-item")}`;
const NAME = `.${CSS.BE("range-item", "name")}`;
const LABELS = `.${CSS.BE("range-item", "labels")}`;
const EMPTY = `.${CSS.BEM("range-item", "labels", "empty")}`;
const TAGS = `.${CSS.BE("range-item", "tags")}`;
// The marks that a group of tags sets while its tags do not fit at full width.
const STACKED = "data-stacked";
const HIDDEN = "data-hidden";

const holdsItem = (node: Node): boolean =>
  node instanceof Element && (node.matches(ITEM) || node.querySelector(ITEM) != null);

// Whether a change adds or removes items or an item's cells, or changes a name, a
// parent's path, or the labels. Other text, such as the duration of a running range,
// leaves the room as it was.
const changesRoom = (r: MutationRecord): boolean => {
  const el = r.target instanceof Element ? r.target : r.target.parentElement;
  if (el?.closest(NAME) != null || el?.closest(LABELS) != null) return true;
  if (r.type === "childList" && el?.matches(ITEM) === true) return true;
  return [...r.addedNodes, ...r.removedNodes].some(holdsItem);
};

// The width a name cell's content takes in full: the name, and its parent's path where
// the item shows one.
const content = (cell: Element | null): number => {
  if (cell == null) return 0;
  const parts = Array.from(cell.children);
  const gap = parseFloat(getComputedStyle(cell).columnGap) || 0;
  return math.sum(parts.map((p) => p.scrollWidth)) + gap * (parts.length - 1);
};

// The width an item's labels take in full. Labels that run short do not tell, so they
// ask for all the room they can get.
const labelsWidth = (item: Element): number => {
  const tags = item.querySelector(TAGS);
  if (tags == null) return 0;
  if (tags.matches(`[${STACKED}]`) || tags.querySelector(`[${HIDDEN}]`) != null)
    return Infinity;
  const cs = getComputedStyle(tags);
  const parts = Array.from(tags.children).filter(
    (c) => getComputedStyle(c).display !== "none",
  );
  const frame = [
    cs.paddingLeft,
    cs.paddingRight,
    cs.borderLeftWidth,
    cs.borderRightWidth,
  ].map((v) => parseFloat(v) || 0);
  const gaps = (parseFloat(cs.columnGap) || 0) * Math.max(0, parts.length - 1);
  return Math.ceil(math.sum([...frame, ...parts.map(width)]) + gaps);
};

/**
 * Sets `--console-range-labels-room` on the list to the width of its labels column.
 * The column takes what the items with labels leave once every name has its full width.
 * Labels that need more take it from the names longer than a cap.
 */
const fit = (list: HTMLElement | null): void => {
  if (list == null) return;
  // An item with no labels leaves its room to its name, so it has no part in the column.
  const items = Array.from(list.querySelectorAll(ITEM)).filter(
    (item) => item.querySelector(`:scope > ${LABELS}:not(${EMPTY})`) != null,
  );
  if (items.length === 0) return;
  const [first] = items;
  const cs = getComputedStyle(first);
  const children = Array.from(first.children);
  const flexible = ["indent", "name", "labels"].map((n) => part(first, n));
  const fixed = math.sum(
    children
      .filter((c) => !flexible.includes(c) && getComputedStyle(c).display !== "none")
      .map((c) => width(c)),
  );
  const shown = children.filter((c) => getComputedStyle(c).display !== "none");
  const rest =
    fixed +
    parseFloat(cs.columnGap || "0") * (shown.length - 1) +
    parseFloat(cs.paddingLeft) +
    parseFloat(cs.paddingRight);
  const names = Math.max(
    ...items.map((item) => width(part(item, "indent")) + content(part(item, "name"))),
  );
  const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
  const free = width(first) - rest;
  const left = Math.max(0, free - names);
  const most = Math.max(left, free - NAME_CAP * rem);
  const room = Math.max(left, Math.min(most, Math.max(...items.map(labelsWidth))));
  // A change styles every item again, so set it only when it changes.
  const value = `${room}px`;
  if (list.style.getPropertyValue("--console-range-labels-room") !== value)
    list.style.setProperty("--console-range-labels-room", value);
};

/**
 * @returns a ref for a range list. Each list it attaches to keeps its labels room
 * fitted until it unmounts, so a list that mounts again fits again.
 */
export const useLabelsRoom = (): RefCallback<HTMLElement> => {
  // Made before the tags' observer, so it reads widths before the tags write theirs.
  const [resize] = useState(
    () =>
      new ResizeObserver(([entry]) =>
        fit(entry.target.closest<HTMLElement>(`.${CSS.BE("range-tree", "list")}`)),
      ),
  );
  return (list) => {
    if (list == null) return;
    // Fitting as each item first lays out reads widths with no extra layout.
    resize.observe(list);
    const observed = new WeakSet<Element>();
    let frame = 0;
    const observe = (): void => {
      frame = 0;
      for (const item of list.querySelectorAll(ITEM)) {
        if (observed.has(item)) continue;
        observed.add(item);
        resize.observe(item);
      }
    };
    // A name or a parent's path that loads or changes leaves the items' widths as they
    // were, so only the content tells.
    const mutations = new MutationObserver((records) => {
      if (!records.some(changesRoom)) return;
      // Items can mount while the browser delivers resizes, which skips an observation
      // made then and reports a loop error. New items wait for the next frame.
      if (frame === 0) frame = requestAnimationFrame(observe);
      fit(list);
    });
    mutations.observe(list, { childList: true, subtree: true, characterData: true });
    // Tags that fit again tell how much room they need. They can change while the
    // browser delivers resizes, so the fit waits for the next frame.
    let refit = 0;
    const steps = new MutationObserver(() => {
      if (refit !== 0) return;
      refit = requestAnimationFrame(() => {
        refit = 0;
        fit(list);
      });
    });
    steps.observe(list, { subtree: true, attributeFilter: [STACKED, HIDDEN] });
    observe();
    return () => {
      cancelAnimationFrame(frame);
      cancelAnimationFrame(refit);
      steps.disconnect();
      resize.disconnect();
      mutations.disconnect();
    };
  };
};
