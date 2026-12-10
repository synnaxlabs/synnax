// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { CSS } from "@/css";

interface Run {
  text: string;
  match: boolean;
}

// The runs share one wrapper, so a flex parent lays them out as one item, with no gap.
const RUNS_CLASS = CSS.BE("text", "runs");
const MARK_CLASS = CSS.BE("text", "mark");

// Splits words and matches them the same way as the Core search index, so a result
// shows the words that made it match. x/testdata/search/vectors.json pins both rules.
const SEPARATORS = /[\s_.\-/]+/;
const WORD = /[^\s_.\-/]+/g;
// The shortest token that matches a word within one edit.
const MIN_FUZZY_LENGTH = 3;

const tokenize = (term: string): string[] =>
  term
    .toLowerCase()
    .split(SEPARATORS)
    .filter((token) => token.length > 0);

// Reports whether a and b differ by at most one inserted, deleted, or changed letter.
const withinOneEdit = (a: string[], b: string[]): boolean => {
  if (Math.abs(a.length - b.length) > 1) return false;
  let i = 0;
  while (i < a.length && i < b.length && a[i] === b[i]) i++;
  const rest = (x: string[], from: number): string => x.slice(from).join("");
  if (a.length === b.length) return rest(a, i + 1) === rest(b, i + 1);
  if (a.length > b.length) return rest(a, i + 1) === rest(b, i);
  return rest(a, i) === rest(b, i + 1);
};

// Returns how much of the word a token matches: its start when the word begins with the
// token, the whole word when the two are within one edit, and 0 when they do not match.
const matchLength = (word: string, token: string): number => {
  const lower = word.toLowerCase();
  if (lower.startsWith(token)) return token.length;
  const letters = [...token];
  if (letters.length < MIN_FUZZY_LENGTH) return 0;
  return withinOneEdit([...lower], letters) ? word.length : 0;
};

/**
 * @returns the index of the first word of the text that a token of the term matches, by
 * the rule that marks matched words, or -1 when no word matches.
 */
export const firstMatch = (text: string, term: string): number => {
  const tokens = tokenize(term);
  for (const { 0: word, index } of text.matchAll(WORD))
    if (tokens.some((token) => matchLength(word, token) > 0)) return index;
  return -1;
};

// Returns null when no word matches, so the text renders as it would with no term.
const split = (text: string, term: string): Run[] | null => {
  const tokens = tokenize(term);
  const runs: Run[] = [];
  let plainStart = 0;
  let lastWordEnd = 0;
  for (const { 0: word, index } of text.matchAll(WORD)) {
    const length = tokens.reduce(
      (longest, token) => Math.max(longest, matchLength(word, token)),
      0,
    );
    const previous = runs.at(-1);
    const joined = previous?.match === true && plainStart === lastWordEnd;
    lastWordEnd = index + word.length;
    if (length === 0) continue;
    if (joined) previous.text += text.slice(plainStart, index + length);
    else {
      if (index > plainStart)
        runs.push({ text: text.slice(plainStart, index), match: false });
      runs.push({ text: text.slice(index, index + length), match: true });
    }
    plainStart = index + length;
  }
  if (runs.length === 0) return null;
  if (plainStart < text.length)
    runs.push({ text: text.slice(plainStart), match: false });
  return runs;
};

/**
 * Renders text with the start of each word that a token of the term begins tinted, and
 * each whole word that a token of three or more letters matches within one edit. A
 * separator between two wholly tinted words is tinted too, so press_pt_0 tints as one
 * run in press_pt_02. Returns the text unchanged when nothing matches.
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
    el.textContent = text;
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
