// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefObject, useRef, useState } from "react";

import { type Copied, createCopies, useCopies } from "@/clipboard/Provider";

/** Props for {@link useTriggers}. */
export interface UseTriggersProps {
  /** The MIME type of the payload. */
  mime: string;
  /** The element whose clipboard events do the work. */
  container?: RefObject<HTMLElement | null>;
  /**
   * Whether the paste handler also takes plain text, which another program can copy.
   * Where the browser refuses to fire a paste, `paste` then reads the text of the
   * clipboard, and the browser can ask the person to allow it. The event that it fires
   * holds the payload of the copy that wrote the text, of any MIME type. Defaults to
   * false.
   */
  takesText?: boolean;
  /** Called when `paste` can read no text and has no earlier copy to paste. */
  onBlocked?: () => void;
}

/** Return value of {@link useTriggers}. */
export interface UseTriggersReturn {
  copy: () => void;
  /** Fires a copy event during which `isCutting` is true. */
  cut: () => void;
  paste: () => void;
  /** Keeps the payload and the text that a copy event wrote, for a later paste. */
  remember: (payload: string, text?: string) => void;
  /** @returns whether the copy event in progress comes from `cut`. */
  isCutting: () => boolean;
}

const TEXT = "text/plain";

// The text of the clipboard, or null when the browser does not give it. A page on plain
// http has no clipboard to read.
const readText = async (): Promise<string | null> => {
  const { clipboard }: { clipboard?: Clipboard } = navigator;
  if (clipboard == null) return null;
  try {
    return await clipboard.readText();
  } catch {
    return null;
  }
};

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
 * writes, and removes the content when `isCutting` is true. A {@link Provider} shares
 * the last copy with the other elements in it.
 */
export const useTriggers = ({
  mime,
  container,
  takesText = false,
  onBlocked,
}: UseTriggersProps): UseTriggersReturn => {
  const cuttingRef = useRef(false);
  const [own] = useState(createCopies);
  const copies = useCopies() ?? own;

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

  // Chromium refuses execCommand("paste"). A synthetic event flows through the normal
  // handler.
  const fire = ({ mime, payload, text }: Partial<Copied>): void => {
    const data = new DataTransfer();
    if (mime != null && payload != null) data.setData(mime, payload);
    if (text != null) data.setData(TEXT, text);
    container?.current?.dispatchEvent(
      new ClipboardEvent("paste", { clipboardData: data, bubbles: true }),
    );
  };

  const pasteText = async (): Promise<void> => {
    const text = await readText();
    // A web page can read only the text, so the same text means that the copy which
    // wrote it is still on the clipboard. It can be a copy of another kind.
    const copied = text == null ? copies.get(mime) : (copies.find(text) ?? { text });
    if (copied != null) fire(copied);
    else onBlocked?.();
  };

  const paste = (): void => {
    if (container?.current == null || exec("paste")) return;
    if (takesText) {
      void pasteText();
      return;
    }
    const copied = copies.get(mime);
    if (copied != null) fire(copied);
  };

  return {
    copy: () => void exec("copy"),
    cut,
    paste,
    remember: (payload, text) => copies.add({ mime, payload, text }),
    isCutting: () => cuttingRef.current,
  };
};
