// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { HastPluginDefinition } from "satteri";

/**
 * Gives a heading that skips a level the level that a screen reader should say, so the
 * outline of an article has no holes: an h4 right below an h2 reads as level 3. The
 * element, and so its look and its anchor, stay the same. The title of the page is
 * level 1.
 */
export const headingLevels = (): HastPluginDefinition => {
  // The depths of the headings that hold the current one, from the title down.
  const open = [1];
  return {
    name: "heading-levels",
    element: {
      filter: ["h1", "h2", "h3", "h4", "h5", "h6"],
      visit: (node, ctx) => {
        const depth = Number(node.tagName.slice(1));
        while (open.length > 0 && open[open.length - 1] >= depth) open.pop();
        open.push(depth);
        if (open.length < depth)
          ctx.setProperty(node, "ariaLevel", String(open.length));
      },
    },
  };
};
