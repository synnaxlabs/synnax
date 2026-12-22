// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { escapeHTML } from "@synnaxlabs/site-common/util/html";

import type { Page } from "@/util/pages";

/** Renders a page as an RSS item, with its link resolved against the site URL. */
export const rssItem = (
  { route, title, description, published }: Page,
  site: URL | undefined,
): string => {
  const link = new URL(route, site).href;
  const date = published?.toUTCString() ?? "";
  return `<item>
<title>${escapeHTML(title)}</title>
<link>${link}</link>
<guid>${link}</guid>
<description>${escapeHTML(description)}</description>
<pubDate>${date}</pubDate>
</item>`;
};
