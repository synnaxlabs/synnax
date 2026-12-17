// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { rssItem } from "@/util/rss";

const SITE = new URL("https://docs.synnaxlabs.com");

describe("rssItem", () => {
  it("should escape the title and description", () => {
    const item = rssItem(
      { route: "/blog/a", title: "Cats & <dogs>", description: `"Quoted" 'text'` },
      SITE,
    );
    expect(item).toContain("<title>Cats &amp; &lt;dogs&gt;</title>");
    expect(item).toContain(
      "<description>&quot;Quoted&quot; &#39;text&#39;</description>",
    );
  });

  it("should resolve the link against the site", () => {
    const item = rssItem({ route: "/blog/a", title: "A", description: "B" }, SITE);
    expect(item).toContain("<link>https://docs.synnaxlabs.com/blog/a</link>");
    expect(item).toContain("<guid>https://docs.synnaxlabs.com/blog/a</guid>");
  });

  it("should write the publish date in UTC", () => {
    const published = new Date(Date.UTC(2026, 0, 2, 3, 4, 5));
    const item = rssItem(
      { route: "/blog/a", title: "A", description: "B", published },
      SITE,
    );
    expect(item).toContain("<pubDate>Fri, 02 Jan 2026 03:04:05 GMT</pubDate>");
  });

  it("should leave the publish date empty for an undated page", () => {
    const item = rssItem({ route: "/blog/a", title: "A", description: "B" }, SITE);
    expect(item).toContain("<pubDate></pubDate>");
  });
});
