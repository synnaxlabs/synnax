// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, text } from "@synnaxlabs/site-common/testutil/hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import TimeRangeDiagram from "@/pages/reference/client/_TimeRangeDiagram.astro";
import { createContainer } from "@/testutil/container";

// The room inside the frame on a phone 360 px wide.
const PHONE_ROOM = 306;

describe("TimeRangeDiagram", () => {
  it("should draw a wide layout and a narrow one that fits a phone", async () => {
    const container = await createContainer();
    const html = await container.renderToString(TimeRangeDiagram);
    const [wide, narrow, ...rest] = elements(fromHtml(html, { fragment: true })).filter(
      ({ tagName }) => tagName === "svg",
    );
    expect(rest).toEqual([]);
    // The shared diagram styles show one of the two by these classes.
    expect(wide.properties.className).toContain("block-diagram__svg--wide");
    expect(narrow.properties.className).toContain("block-diagram__svg--narrow");
    expect(Number(narrow.properties.width)).toBeLessThanOrEqual(PHONE_ROOM);
    expect(Number(wide.properties.width)).toBeGreaterThan(PHONE_ROOM);
    expect(text(narrow)).toEqual(text(wide));
  });
});
