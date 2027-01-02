// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Rebuilds the box of the element, because WebKit can keep the old layout of text that
 * changes. Chromium lays out the page at once for it. The element has its new box on
 * return, because Firefox drops a key that reaches an editable element without one.
 */
export const triggerReflow = (el: HTMLElement): void => {
  if (el == null) return;
  /* eslint-disable @typescript-eslint/no-unused-expressions */
  el.style.display = "none";
  el.offsetHeight;
  el.style.display = "";
  el.offsetHeight;
  /* eslint-enable @typescript-eslint/no-unused-expressions */
};
