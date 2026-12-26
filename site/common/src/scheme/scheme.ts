// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Plugin } from "postcss";

/** A color scheme that a reader can prefer. */
export type Scheme = "light" | "dark";

const QUERY = /prefers-color-scheme/;
const EXACT = /^\(\s*prefers-color-scheme\s*:\s*(light|dark)\s*\)$/;

/**
 * Builds a PostCSS plugin for a site with one color scheme. The rules for that scheme
 * always apply, and the rules for the other one go away, so the reader's preference has
 * no effect. Fails on a media query that joins the scheme with another condition.
 */
export const fix = (scheme: Scheme): Plugin => ({
  postcssPlugin: "fix-color-scheme",
  AtRule: {
    media: (rule) => {
      if (!QUERY.test(rule.params)) return;
      const match = EXACT.exec(rule.params.trim());
      if (match == null)
        throw rule.error(`cannot fix the color scheme of @media ${rule.params}`);
      if (match[1] === scheme) rule.replaceWith(rule.nodes ?? []);
      else rule.remove();
    },
  },
});
