// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Channel } from "@tauri-apps/api/core";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { onTestFinished } from "vitest";

/** What the Console asked Tauri to build: a menu, a submenu, or an item. */
export interface Native {
  kind: string;
  id?: string;
  text?: string;
  enabled?: boolean;
  accelerator?: string | null;
  items: (Native | string)[];
  click?: () => void;
  /** Whether the Console closed it, which frees it in Tauri. */
  closed: boolean;
}

interface Options {
  id?: string;
  text?: string;
  enabled?: boolean;
  accelerator?: string;
  items?: unknown[];
}

export interface MockedMenus {
  /** The menu that Tauri shows as the menu bar now. */
  app: () => Native | undefined;
  /** Each menu, submenu, and item that the Console built. */
  created: () => Native[];
}

const answerNothing = (): null => null;

/**
 * Stands in for Tauri's menu plugin, and keeps what the Console built.
 * @param fallback - Answers each other call to Tauri.
 */
export const mockMenus = (
  fallback: (cmd: string) => unknown = answerNothing,
): MockedMenus => {
  const byRid = new Map<number, Native>();
  let app: number | undefined;
  mockIPC((cmd, payload) => {
    const args = (payload ?? {}) as Record<string, unknown>;
    const target = byRid.get(args.rid as number);
    switch (cmd) {
      case "plugin:menu|new": {
        const rid = byRid.size + 1;
        const options = (args.options ?? {}) as Options;
        const handler = args.handler as Channel<string>;
        byRid.set(rid, {
          kind: args.kind as string,
          id: options.id,
          text: options.text,
          enabled: options.enabled,
          accelerator: options.accelerator ?? null,
          items: (options.items ?? []).map((item) =>
            Array.isArray(item)
              ? (byRid.get(item[0] as number) as Native)
              : String((item as { item: unknown }).item),
          ),
          click: () => handler.onmessage(String(rid)),
          closed: false,
        });
        return [rid, String(rid)];
      }
      case "plugin:menu|set_enabled":
        if (target != null) target.enabled = args.enabled as boolean;
        return null;
      case "plugin:menu|set_accelerator":
        if (target != null) target.accelerator = args.accelerator as string | null;
        return null;
      case "plugin:menu|set_as_app_menu":
        app = args.rid as number;
        return null;
      case "plugin:resources|close":
        if (target != null) target.closed = true;
        return null;
      default:
        return fallback(cmd);
    }
  });
  onTestFinished(clearMocks);
  return {
    app: () => (app == null ? undefined : byRid.get(app)),
    created: () => [...byRid.values()],
  };
};

/**
 * @returns the item with the given text that the Console built.
 * @throws {Error} if the Console built no such item.
 */
export const item = (created: Native[], text: string): Native => {
  const found = created.find((n) => n.kind === "MenuItem" && n.text === text);
  if (found == null) throw new Error(`no item ${text}`);
  return found;
};
