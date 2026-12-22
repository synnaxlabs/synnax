// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { hashTarget } from "@synnaxlabs/site-common/util/hash";

// Marks the pane while it opens with no transition.
const INSTANT_CLASS = "hmi-sources--instant";

const isSource = (el: Element): boolean =>
  el.id === "sources" || el.id.startsWith("source-");

// Opens the closed pane at once, with no transition, so the browser can scroll to the
// source.
const reveal = (target: HTMLElement | null): HTMLElement | null => {
  if (target == null || !isSource(target)) return null;
  const pane = target.closest("details");
  if (pane == null || pane.open) return null;
  pane.classList.add(INSTANT_CLASS);
  pane.open = true;
  requestAnimationFrame(() => pane.classList.remove(INSTANT_CLASS));
  return target;
};

const revealHashTarget = (): void => reveal(hashTarget())?.scrollIntoView();

/**
 * Starts opening the closed sources pane when a citation or the URL hash points into
 * it. It follows page swaps by itself.
 *
 * @returns a function that stops listening.
 */
export const start = (): (() => void) => {
  const controller = new AbortController();
  const { signal } = controller;
  revealHashTarget();
  document.addEventListener("astro:page-load", revealHashTarget, { signal });
  window.addEventListener("hashchange", revealHashTarget, { signal });
  // The capture phase is before the router, which then scrolls to the open source.
  document.addEventListener(
    "click",
    (e) => {
      if (!(e.target instanceof Element)) return;
      const link = e.target.closest<HTMLAnchorElement>("a[href^='#']");
      if (link != null) reveal(hashTarget(link.hash));
    },
    { capture: true, signal },
  );
  return () => controller.abort();
};
