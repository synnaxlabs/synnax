// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Mock, vi } from "vitest";

// Reads each item and keeps nothing, as a granted clipboard does. A read handles the
// rejection of an item that its writer cancels.
const write = async (items: ClipboardItem[]): Promise<void> => {
  await Promise.allSettled(
    items.flatMap((item) => item.types.map(async (type) => await item.getType(type))),
  );
};

/**
 * Installs a spy in place of navigator.clipboard.writeText (an unmockable browser seam
 * with no injection point) and returns it. By default the spy resolves; pass an
 * implementation to simulate a rejection. navigator.clipboard.write reads each item and
 * keeps nothing. Call from a beforeEach so each test gets a fresh spy.
 */
export const stubClipboardWriteText = (
  impl: (text: string) => Promise<void> = async () => {},
): Mock => {
  const writeText = vi.fn(impl);
  Object.defineProperty(navigator, "clipboard", {
    value: { write, writeText },
    configurable: true,
  });
  return writeText;
};

/** A ClipboardItem that {@link stubClipboardWrite} installs. */
export interface ClipboardItemStub {
  data: Record<string, Blob>;
}

/**
 * Installs a ClipboardItem global, which jsdom lacks, and a spy in place of
 * navigator.clipboard.write. A writeText from {@link stubClipboardWriteText} stays.
 * Returns the spy, which receives the written items. Remove the global with
 * vi.unstubAllGlobals.
 */
export const stubClipboardWrite = (
  impl: (items: ClipboardItemStub[]) => Promise<void> = async () => {},
): Mock<(items: ClipboardItemStub[]) => Promise<void>> => {
  const write = vi.fn(impl);
  vi.stubGlobal(
    "ClipboardItem",
    class implements ClipboardItemStub {
      constructor(readonly data: Record<string, Blob>) {}
    },
  );
  Object.defineProperty(navigator, "clipboard", {
    value: { ...navigator.clipboard, write },
    configurable: true,
  });
  return write;
};

/** Removes navigator.clipboard, as an insecure context or an old engine does. */
export const stubClipboardUnavailable = (): void => {
  Object.defineProperty(navigator, "clipboard", {
    value: undefined,
    configurable: true,
  });
};

/** Removes document.execCommand, as an engine that dropped it would. */
export const stubCopyCommandUnavailable = (): void => {
  Object.defineProperty(document, "execCommand", {
    value: undefined,
    configurable: true,
  });
};

/** Replaces document.execCommand with one that throws, as a locked-down engine does. */
export const stubCopyCommandThrowing = (): void => {
  Object.defineProperty(document, "execCommand", {
    value: (): boolean => {
      throw new Error("blocked");
    },
    configurable: true,
  });
};

/**
 * Replaces document.execCommand, which jsdom does not implement. The returned spy
 * receives the text the browser would have copied, taken from the caller's selection.
 * Pass false for a command the browser refuses.
 */
export const stubCopyCommand = (succeeds: boolean = true): Mock => {
  const copied = vi.fn();
  Object.defineProperty(document, "execCommand", {
    value: (command: string): boolean => {
      if (command !== "copy") return false;
      // The last one, since the caller appends its scratch element to the body.
      const el = Array.from(
        document.querySelectorAll<HTMLTextAreaElement>("textarea"),
      ).at(-1);
      if (el == null) return false;
      copied(el.value.slice(el.selectionStart ?? 0, el.selectionEnd ?? 0));
      return succeeds;
    },
    configurable: true,
  });
  return copied;
};

class TestClipboardEvent extends Event {
  readonly clipboardData: DataTransfer | null;

  constructor(type: string, init?: ClipboardEventInit) {
    super(type, init);
    this.clipboardData = init?.clipboardData ?? null;
  }
}

/**
 * Makes the browser refuse to paste for a page, as Chromium does, so a menu fires a
 * paste event itself. The page reads `text` from the clipboard, and nothing without it.
 * Installs ClipboardEvent too, which jsdom lacks.
 */
export const stubPasteRefused = (text?: string): void => {
  Object.assign(globalThis, { ClipboardEvent: TestClipboardEvent });
  Object.defineProperty(document, "execCommand", {
    value: () => false,
    configurable: true,
  });
  Object.defineProperty(navigator, "clipboard", {
    value:
      text == null ? undefined : { readText: async () => await Promise.resolve(text) },
    configurable: true,
  });
};
