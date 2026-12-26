// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture } from "@synnaxlabs/site-common/analytics";

const PREFIX = "#from-";

/** Links to the contact page and names the place on the site that holds the link. */
export const contactHref = (location: string): string => `/contact${PREFIX}${location}`;

/** Returns whether a `contactHref` link brought the visitor here. */
const captureArrival = (): boolean => {
  const { hash, pathname, search } = window.location;
  if (!hash.startsWith(PREFIX)) return false;
  capture("contact_clicked", { location: hash.slice(PREFIX.length) });
  // Without the fragment, a reload or a shared address does not count again.
  window.history.replaceState(window.history.state, "", pathname + search);
  return true;
};

/**
 * Sends `contact_clicked` for each visitor a `contactHref` link brings to this page.
 * The page they leave can unload before PostHog loads, which would lose the event.
 */
export const trackArrivals = (): void => {
  captureArrival();
  // A link followed on the contact page itself changes only the fragment, so the page
  // stays where the visitor scrolled it.
  window.addEventListener("hashchange", () => {
    if (captureArrival()) window.scrollTo(0, 0);
  });
};
