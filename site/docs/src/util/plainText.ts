// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { remark } from "remark";
import remarkGfm from "remark-gfm";
import stripMarkdown from "strip-markdown";

import { toText } from "../components/keys/text.ts";

// A Keys tag, with its keys prop anywhere in it. The value can hold the other quote, as
// in "Mod+'".
const KEYS = /<Keys\s(?:[^>]*?\s)?keys=\{?(["'])(.+?)\1\}?[^>]*\/>/g;

const purgeImports = (content: string): string =>
  content
    .replace(/^import\s+.*?;\s*$/gm, "")
    .replace(/^export\s+.*?;\s*$/gm, "")
    .replace(KEYS, (_, _quote, keys: string) => toText(keys))
    // Remove JSX components (self-closing and with children)
    .replace(/<[A-Z][\w.]*[^>]*\/>/g, "")
    .replace(/<[A-Z][\w.]*[^>]*>[\s\S]*?<\/[A-Z][\w.]*>/g, "")
    .trim();

/** @returns the text of an MDX page for the search index, without its components. */
export const fromMDX = async (content: string): Promise<string> => {
  const result = await remark()
    .use(remarkGfm)
    .use(stripMarkdown)
    .process(purgeImports(content));
  return String(result).replace(/\s+/g, " ").trim();
};
