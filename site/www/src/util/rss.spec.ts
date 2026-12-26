// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import type { Post } from "@/util/posts";
import { rssItem } from "@/util/rss";

const SITE = new URL("https://www.synnaxlabs.com");

const POST: Post = {
  route: "/blog/a",
  title: "A",
  description: "B",
  published: new Date(Date.UTC(2026, 0, 2, 3, 4, 5)),
};

describe("rssItem", () => {
  it("should escape the title and description", () => {
    const item = rssItem(
      { ...POST, title: "Cats & <dogs>", description: `"Quoted" 'text'` },
      SITE,
    );
    expect(item).toContain("<title>Cats &amp; &lt;dogs&gt;</title>");
    expect(item).toContain(
      "<description>&quot;Quoted&quot; &#39;text&#39;</description>",
    );
  });

  it("should resolve the link against the site", () => {
    const item = rssItem(POST, SITE);
    expect(item).toContain("<link>https://www.synnaxlabs.com/blog/a</link>");
    expect(item).toContain("<guid>https://www.synnaxlabs.com/blog/a</guid>");
  });

  it("should keep the id of a post that first shipped at another URL", () => {
    const guid = "https://docs.synnaxlabs.com/blog/a";
    const item = rssItem({ ...POST, guid }, SITE);
    expect(item).toContain("<link>https://www.synnaxlabs.com/blog/a</link>");
    expect(item).toContain(`<guid>${guid}</guid>`);
  });

  it("should write the publish date in UTC", () => {
    const item = rssItem(POST, SITE);
    expect(item).toContain("<pubDate>Fri, 02 Jan 2026 03:04:05 GMT</pubDate>");
  });
});
