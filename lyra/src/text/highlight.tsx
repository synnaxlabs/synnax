// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { search } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";

interface Run {
  text: string;
  match: boolean;
}

// The runs share one wrapper, so a flex parent lays them out as one item, with no gap.
const RUNS_CLASS = CSS.BE("text", "runs");
const MARK_CLASS = CSS.BE("text", "mark");

/**
 * @returns the index of the first word of the text that a word of the term matches, by
 * the rule that marks matched words, or -1 when no word matches.
 */
export const firstMatch = (text: string, term: string): number =>
  search.words(text, term).find(({ matched }) => matched > 0)?.index ?? -1;

// Returns null when no word matches, so the text renders as it would with no term.
const split = (text: string, term: string): Run[] | null => {
  const runs: Run[] = [];
  let plainStart = 0;
  let lastWordEnd = 0;
  for (const { index, length, matched } of search.words(text, term)) {
    const previous = runs.at(-1);
    const joined = previous?.match === true && plainStart === lastWordEnd;
    lastWordEnd = index + length;
    if (matched === 0) continue;
    if (joined) previous.text += text.slice(plainStart, index + matched);
    else {
      if (index > plainStart)
        runs.push({ text: text.slice(plainStart, index), match: false });
      runs.push({ text: text.slice(index, index + matched), match: true });
    }
    plainStart = index + matched;
  }
  if (runs.length === 0) return null;
  if (plainStart < text.length)
    runs.push({ text: text.slice(plainStart), match: false });
  return runs;
};

/**
 * Renders text with the part of each word that the term matches tinted, by the rules of
 * the search index: the start of a word for a prefix, and the whole word for an exact
 * match or a match within one edit. A separator between two wholly tinted words is
 * tinted too, so press_pt_0 tints as one run in press_pt_02. Returns the text unchanged
 * when nothing matches.
 */
export const renderHighlight = (text: string, term: string): ReactElement | string => {
  const runs = split(text, term);
  if (runs == null) return text;
  return (
    <span className={RUNS_CLASS}>
      {runs.map(({ text, match }, i) =>
        match ? (
          <mark key={i} className={MARK_CLASS}>
            {text}
          </mark>
        ) : (
          text
        ),
      )}
    </span>
  );
};

/**
 * Writes the same markup as {@link renderHighlight} into an element React does not
 * manage the children of.
 */
export const paintHighlight = (el: HTMLElement, text: string, term?: string): void => {
  const runs = term == null ? null : split(text, term);
  if (runs == null) {
    // A write of the same text would still lay the page out again.
    if (el.childElementCount > 0 || el.textContent !== text) el.textContent = text;
    return;
  }
  const wrapper = document.createElement("span");
  wrapper.className = RUNS_CLASS;
  wrapper.append(
    ...runs.map(({ text, match }) => {
      if (!match) return text;
      const mark = document.createElement("mark");
      mark.className = MARK_CLASS;
      mark.textContent = text;
      return mark;
    }),
  );
  el.replaceChildren(wrapper);
};
