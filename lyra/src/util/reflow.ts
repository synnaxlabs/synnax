// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Rebuilds the box of the element, because WebKit can keep the old layout of text that
 * changes. Chromium lays out the page at once for it.
 */
export const triggerReflow = (el: HTMLElement): void => {
  if (el == null) return;
  el.style.display = "none";
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  el.offsetHeight;
  el.style.display = "";
};
