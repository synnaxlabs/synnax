// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { normalizeRoute } from "@synnaxlabs/site-common/util/route";

/**
 * Returns the address of a page on the site of another version, or of the start page of
 * that site when it lacks the page.
 * @param missing - The routes that the site lacks, with a space between them.
 */
export const hrefOn = (
  origin: string,
  missing: string | undefined,
  { pathname, search, hash }: Pick<URL, "pathname" | "search" | "hash">,
): string =>
  missing?.split(" ").includes(normalizeRoute(pathname)) === true
    ? `${origin}/`
    : `${origin}${pathname}${search}${hash}`;

/**
 * Keeps the links that `selector` matches on the reader's place in the current page:
 * its path, its query (which holds the tab choices), and its anchor. Each link names
 * the origin of its version in `data-origin`, and the routes that the version lacks in
 * `data-missing`.
 */
export const track = (selector: string): void => {
  const follow = (link: HTMLAnchorElement): void => {
    const { origin = "", missing } = link.dataset;
    link.href = hrefOn(origin, missing, new URL(location.href));
  };
  document.addEventListener("astro:page-load", () => {
    for (const link of document.querySelectorAll<HTMLAnchorElement>(selector))
      follow(link);
  });
  // The tab sync changes the query with no page load, so a link updates on use too,
  // including the context menu that opens or copies it.
  const use = ({ target }: Event): void => {
    if (!(target instanceof Element)) return;
    const link = target.closest<HTMLAnchorElement>(selector);
    if (link != null) follow(link);
  };
  document.addEventListener("click", use, true);
  document.addEventListener("auxclick", use, true);
  document.addEventListener("contextmenu", use, true);
  // A browser builds the drag data from the URL when the drag starts, after the press.
  document.addEventListener("pointerdown", use, true);
};
