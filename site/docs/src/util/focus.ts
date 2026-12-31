// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Puts the focus at the start of a new page, so the next press of Tab reaches its first
 * link. Without it, a page swap leaves the focus on the link in the header or the
 * sidebar that the reader followed. A link to a heading keeps its own place.
 */
export const focusStart = (): void => {
  if (window.location.hash !== "") return;
  const { body } = document;
  body.tabIndex = -1;
  body.focus({ preventScroll: true });
  body.removeAttribute("tabindex");
};
