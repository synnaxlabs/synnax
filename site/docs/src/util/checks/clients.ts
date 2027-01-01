// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Check, Source } from "@/util/checks/check";
import { locate, locateSource } from "@/util/checks/crawl";
import { attrOf, elements, unescapeHTML } from "@/util/checks/html";

// Arc is optional: a block shows it only when it fills the slot.
const REQUIRED = ["console", "python", "typescript"];
const BLOCK = "<Client.Tabs";
const TAB = /<[^>]*\srole="tab"[^>]*>/g;
const MARKUP = /<!--.*?-->|<[^>]*>/g;
const NOTE_PREFIX = /^Not available in [^.]*\.\s*/;

// Strips until none is left, since a removal can join the halves of another tag.
const textOf = (html: string): string => {
  let prev: string;
  do {
    prev = html;
    html = html.replace(MARKUP, "");
  } while (html !== prev);
  return html;
};

const reasonOf = (frame: string, key: string): string => {
  const note = elements(frame, "div", "data-tabs-missing", key)[0];
  if (note == null) return "";
  return unescapeHTML(textOf(note.body)).trim().replace(NOTE_PREFIX, "");
};

/**
 * Finds each client tab block that leaves out Console, Python, or TypeScript without a
 * reason. It warns and does not fail the run until every page gives its reasons.
 */
export const clients = (): Check => {
  const found: { message: string; at: Source | null }[] = [];
  return {
    name: "clients",
    warning: "client tab blocks leave out a client without a reason",
    page: ({ route, html }) => {
      const blocks = elements(html, "div", "data-tabs-query", "client").filter(
        ({ tag }) => attrOf(tag, "data-tabs-picker") == null,
      );
      for (const [i, { body }] of blocks.entries()) {
        const tabs = [...body.matchAll(TAB)].map((m) => attrOf(m[0], "data-tab-key"));
        const missing = REQUIRED.filter(
          (key) => !tabs.includes(key) && reasonOf(body, key) === "",
        );
        if (missing.length === 0) continue;
        found.push({
          message: `${locate(route, BLOCK, i)} - no reason for missing ${missing.join(", ")}`,
          at: locateSource(route, BLOCK, i),
        });
      }
      return [];
    },
    finish: async (ctx) => {
      for (const { message, at } of found) ctx.warn(message, at);
    },
  };
};
