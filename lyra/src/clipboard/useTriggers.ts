// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefObject, useRef } from "react";

/** Props for {@link useTriggers}. */
export interface UseTriggersProps {
  /** The MIME type of the payload. */
  mime: string;
  /** The element whose clipboard events do the work. */
  container?: RefObject<HTMLElement | null>;
}

/** Return value of {@link useTriggers}. */
export interface UseTriggersReturn {
  copy: () => void;
  /** Fires a copy event during which `isCutting` is true. */
  cut: () => void;
  paste: () => void;
  /** Keeps the payload that a copy event wrote, for a later paste. */
  remember: (payload: string) => void;
  /** @returns whether the copy event in progress comes from `cut`. */
  isCutting: () => boolean;
}

// Raises a flag for one call, also when the call throws.
const withFlag = (flag: RefObject<boolean>, call: () => void): void => {
  flag.current = true;
  try {
    call();
  } finally {
    flag.current = false;
  }
};

/**
 * Fires the clipboard events of an element from a menu. The handlers of the element do
 * the work, as they do for the keys. A copy handler calls `remember` with what it
 * writes, and removes the content when `isCutting` is true.
 */
export const useTriggers = ({
  mime,
  container,
}: UseTriggersProps): UseTriggersReturn => {
  const cuttingRef = useRef(false);
  const payloadRef = useRef<string | null>(null);

  const exec = (command: "copy" | "paste"): boolean => {
    const el = container?.current;
    if (el == null) return false;
    el.focus({ preventScroll: true });
    // Chromium sends the event to the caret, or to the body when there is none. The
    // caret replaces selected text, which the browser would copy instead.
    window.getSelection()?.collapse(el, 0);
    // Monaco's clipboard menu actions call execCommand the same way. It is deprecated
    // with no replacement: WebKit's clipboard API rejects custom MIME types. Only
    // these menu triggers use it; the keyboard path fires native events.
    // eslint-disable-next-line @typescript-eslint/no-deprecated
    return document.execCommand(command);
  };

  // Native cut events only fire in editable DOM, so cut copies, then removes.
  const cut = (): void => withFlag(cuttingRef, () => exec("copy"));

  const paste = (): void => {
    // Chromium refuses execCommand("paste"). Replay the last copied payload as a
    // synthetic event so it flows through the normal handler.
    if (exec("paste")) return;
    const el = container?.current;
    const payload = payloadRef.current;
    if (el == null || payload == null) return;
    const data = new DataTransfer();
    data.setData(mime, payload);
    el.dispatchEvent(
      new ClipboardEvent("paste", { clipboardData: data, bubbles: true }),
    );
  };

  return {
    copy: () => void exec("copy"),
    cut,
    paste,
    remember: (payload) => {
      payloadRef.current = payload;
    },
    isCutting: () => cuttingRef.current,
  };
};
