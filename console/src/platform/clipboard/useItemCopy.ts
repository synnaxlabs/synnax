// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import type { ClipboardEvent, DOMAttributes, FocusEvent } from "react";

/** Content is what a copy of items writes, and what its status calls it. */
export interface Content {
  text: string;
  /** html is the same content for a target that takes rich text. */
  html?: string;
  /** what names the content in the status, such as "2 names". */
  what: string;
  /** name is the name of the one item copied, or empty. */
  name: string;
}

/**
 * Makes Cmd+C in an element copy its selected items. Text selected in the element
 * copies as text instead.
 * @param content - Returns the content of the selected items, or null for none.
 * @returns The focus and copy handlers of the element.
 */
export const useItemCopy = (
  content: () => Content | null,
): Required<Pick<DOMAttributes<HTMLElement>, "onFocus" | "onCopy">> => {
  const addStatus = Status.useAdder();
  // Chromium keeps a text selection elsewhere after a click on an item, and sends Cmd+C
  // to that selection. Dropping it sends Cmd+C to the element.
  const onFocus = (e: FocusEvent<HTMLElement>) => {
    const text = window.getSelection();
    if (text == null || text.isCollapsed) return;
    if (!text.getRangeAt(0).intersectsNode(e.currentTarget)) text.removeAllRanges();
  };
  const onCopy = (e: ClipboardEvent<HTMLElement>) => {
    const text = window.getSelection();
    if (
      text != null &&
      !text.isCollapsed &&
      text.getRangeAt(0).intersectsNode(e.currentTarget)
    )
      return;
    const copied = content();
    if (copied == null) return;
    e.preventDefault();
    e.clipboardData.setData("text/plain", copied.text);
    if (copied.html != null) e.clipboardData.setData("text/html", copied.html);
    addStatus({
      variant: "success",
      name: copied.name,
      message: `Copied ${copied.what} to clipboard`,
    });
  };
  return { onFocus, onCopy };
};
