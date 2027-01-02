// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { hashTarget } from "@synnaxlabs/site-common/util/hash";

/**
 * Puts the focus at the start of a new page, or at the heading that its URL names, so
 * the next press of Tab goes on from there. Without it, a page swap leaves the focus on
 * the link in the header or the sidebar that the reader followed.
 */
export const focusStart = (): void => {
  const start = hashTarget() ?? document.body;
  start.tabIndex = -1;
  start.focus({ preventScroll: true });
  start.removeAttribute("tabindex");
};
