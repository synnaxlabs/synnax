// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnlistenFn } from "@tauri-apps/api/event";

import { parse, strip } from "@/platform/link/types";

/** Deps are the runtime bindings a deep link hook relies on. */
export interface Deps {
  /** Resolves the link the app holds on load and has not handled, or null. */
  getCurrentURLs: () => Promise<string[] | null>;
  /** Records that the app has finished handling urls. */
  markHandled: (urls: string[]) => void | Promise<void>;
  /** Calls handler with each link opened while the app runs. */
  onOpenURL: (handler: (urls: string[]) => void) => Promise<UnlistenFn>;
}

export interface Plugin {
  getCurrent: () => Promise<string[] | null>;
  onOpenUrl: (handler: (urls: string[]) => void) => Promise<UnlistenFn>;
}

const HANDLED_KEY = "link.received";

// A link can carry a secret, such as an invite code, so storage keeps only a digest.
const digest = async (urls: string[]): Promise<string> => {
  const bytes = new TextEncoder().encode(JSON.stringify(urls));
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(hash, (b) => b.toString(16).padStart(2, "0")).join("");
};

/**
 * Binds links to the Tauri deep-link plugin. The plugin holds the launch link across
 * reloads, so the tab's session storage records the last link handled. A reload passes
 * on the held link again only when its handling did not finish.
 */
export const createTauriDeps = (
  { getCurrent, onOpenUrl }: Plugin,
  storage: Storage = sessionStorage,
): Deps => ({
  getCurrentURLs: async () => {
    const urls = await getCurrent();
    if (urls == null || storage.getItem(HANDLED_KEY) === (await digest(urls)))
      return null;
    return urls;
  },
  markHandled: async (urls) => storage.setItem(HANDLED_KEY, await digest(urls)),
  onOpenURL: onOpenUrl,
});

/** Page is the part of a browser page that holds a web link. */
export interface Page {
  location: Pick<Location, "href">;
  history: Pick<History, "replaceState">;
}

const HELD_KEY = "link.held";

/**
 * Binds links to the page address. A link opens in a new page load, so the page holds
 * at most one. The tab's session storage keeps the link until it is handled, so a
 * page load that drops it from the address, such as the return from a provider login,
 * still opens it. Handling removes it from both, so a reload does not open it again.
 */
export const createWebDeps = (
  win: Page = window,
  storage: Storage = sessionStorage,
): Deps => ({
  getCurrentURLs: async () => {
    const { href } = win.location;
    if (parse(href) != null) storage.setItem(HELD_KEY, href);
    const held = storage.getItem(HELD_KEY);
    return held == null ? null : [held];
  },
  markHandled: () => {
    storage.removeItem(HELD_KEY);
    win.history.replaceState(null, "", strip(win.location.href));
  },
  onOpenURL: async () => () => {},
});

/** Receives no links. */
export const NOOP_DEPS: Deps = {
  getCurrentURLs: async () => null,
  markHandled: () => {},
  onOpenURL: async () => () => {},
};
