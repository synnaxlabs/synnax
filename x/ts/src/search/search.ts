// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unique } from "@/unique";

// The match weights rank an exact word far above a prefix, and a prefix above a word
// within one edit.
const EXACT_WEIGHT = 100;
const PREFIX_WEIGHT = 10;
const FUZZY_WEIGHT = 1;

const MAX_QUERY_WORDS = 64;
const MAX_TOKEN_RUNES = 255;
// A shorter word is one edit from every word of its length, so "2" would match "1".
const MIN_FUZZY_RUNES = 3;

// White_Space is the set Go's unicode.IsSpace uses. \s differs on U+0085 and U+FEFF.
const WORD = /[^\p{White_Space}_\-./]+/gu;

const truncate = (token: string): string => {
  const runes = Array.from(token);
  return runes.length > MAX_TOKEN_RUNES
    ? runes.slice(0, MAX_TOKEN_RUNES).join("")
    : token;
};

// Lowercases each rune alone, as Go's strings.ToLower does. String.toLowerCase turns
// "İ" into "i" and a combining dot, and a final "Σ" into "ς".
const lower = (text: string): string =>
  Array.from(text, (rune) => {
    const [first] = rune.toLowerCase();
    return first;
  }).join("");

const tokenize = (text: string): string[] =>
  Array.from(lower(text).matchAll(WORD), ([token]) => truncate(token));

const queryWords = (term: string): string[] => tokenize(term).slice(0, MAX_QUERY_WORDS);

const withinOneEdit = (a: string[], b: string[]): boolean => {
  if (Math.abs(a.length - b.length) > 1) return false;
  let i = 0;
  let j = 0;
  let edits = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) {
      i++;
      j++;
      continue;
    }
    if (++edits > 1) return false;
    if (a.length > b.length) i++;
    else if (a.length < b.length) j++;
    else {
      i++;
      j++;
    }
  }
  return edits + (a.length - i) + (b.length - j) <= 1;
};

const weight = (word: string, wordRunes: string[], token: string): number => {
  if (token === word) return EXACT_WEIGHT;
  if (token.startsWith(word)) return PREFIX_WEIGHT;
  if (
    wordRunes.length >= MIN_FUZZY_RUNES &&
    withinOneEdit(wordRunes, Array.from(token))
  )
    return FUZZY_WEIGHT;
  return 0;
};

interface Score {
  score: number;
  matched: number;
}

const score = (tokens: string[], words: string[], typos: boolean = true): Score => {
  let total = 0;
  let matched = 0;
  for (const word of words) {
    const runes = Array.from(word);
    let best = 0;
    for (const token of tokens) best = Math.max(best, weight(word, runes, token));
    if (!typos && best === FUZZY_WEIGHT) best = 0;
    if (best > 0) {
      total += best;
      matched++;
    }
  }
  return { score: total, matched };
};

const equal = (a: string[], b: string[]): boolean =>
  a.length === b.length && a.every((token, i) => token === b[i]);

interface Entry {
  /** The words of each text. */
  texts: string[][];
  /** The unique words of all texts. */
  tokens: string[];
}

/**
 * A full-text index of entries keyed by K. It splits text into lowercase words at
 * whitespace, '_', '-', '.', and '/', and matches each word of a search exactly, by
 * prefix, or, for a word of at least three runes, within one rune edit. The Core's
 * search index uses the same rules, so the two find the same entries.
 * x/testdata/search/vectors.json pins both.
 */
export class Index<K> {
  private readonly entries = new Map<K, Entry>();

  /** Indexes key under the words of every text, replacing any text it had. */
  set(key: K, ...text: string[]): void {
    const texts = text.map(tokenize);
    this.entries.set(key, { texts, tokens: unique.unique(texts.flat()) });
  }

  /** Removes key from the index. */
  delete(key: K): void {
    this.entries.delete(key);
  }

  /**
   * Returns the keys that match every word of term, closest match first. A key with a
   * text that has the words of term and no others ranks above every other key. When no
   * key matches every word, returns the keys that match any word. Reads only the first
   * 64 words of term, and returns at most limit keys, or every key when limit is 0.
   */
  search(term: string, limit: number = 0): K[] {
    const words = queryWords(term);
    if (words.length === 0) return [];
    const matches: Array<
      { key: K; exact: number; tokens: number; order: number } & Score
    > = [];
    let order = 0;
    for (const [key, { texts, tokens }] of this.entries) {
      const s = score(tokens, words);
      if (s.matched > 0) {
        const exact = texts.some((text) => equal(text, words)) ? 1 : 0;
        matches.push({ key, exact, tokens: tokens.length, order, ...s });
      }
      order++;
    }
    const complete = matches.filter(({ matched }) => matched === words.length);
    const kept = complete.length > 0 ? complete : matches;
    kept.sort(
      (a, b) =>
        b.exact - a.exact ||
        b.score - a.score ||
        a.tokens - b.tokens ||
        a.order - b.order,
    );
    const keys = kept.map(({ key }) => key);
    return limit > 0 ? keys.slice(0, limit) : keys;
  }
}

/** Returns true if term has no words, such as a space or a dot. It matches any text. */
export const isBlank = (term: string): boolean => queryWords(term).length === 0;

export interface MatchOptions {
  /** Whether a word also matches within one edit. Defaults to true. */
  typos?: boolean;
}

/**
 * Returns true if every word of term matches a word of text by the rules of
 * {@link Index}, or if term has no words.
 */
export const matches = (
  text: string,
  term: string,
  { typos = true }: MatchOptions = {},
): boolean => {
  const words = queryWords(term);
  return (
    words.length === 0 || score(tokenize(text), words, typos).matched === words.length
  );
};

/** A word of a text, and how much of its start a term matches. */
export interface Word {
  /** Where the word starts in the text, in UTF-16 code units. */
  index: number;
  /** The length of the word, in UTF-16 code units. */
  length: number;
  /**
   * The length of the start of the word that a word of the term matches, in UTF-16 code
   * units: the whole word for an exact match or a match within one edit, the term's
   * word for a prefix, and 0 when nothing matches.
   */
  matched: number;
}

/**
 * Splits text into words by the rules of {@link Index}, and gives how much of each word
 * the term matches, so a caller can mark the words that made an entry match.
 */
export const words = (
  text: string,
  term: string,
  { typos = true }: MatchOptions = {},
): Word[] => {
  const query = queryWords(term).map((word) => ({ word, runes: Array.from(word) }));
  return Array.from(text.matchAll(WORD), ({ 0: word, index }) => {
    const runes = Array.from(word);
    const token = truncate(lower(word));
    let matched = 0;
    for (const q of query) {
      const w = weight(q.word, q.runes, token);
      if (w === 0 || (!typos && w === FUZZY_WEIGHT)) continue;
      // lower keeps one rune for each rune, so a prefix of the token is as many
      // runes of the word.
      const length =
        w === PREFIX_WEIGHT
          ? runes.slice(0, q.runes.length).join("").length
          : word.length;
      matched = Math.max(matched, length);
    }
    return { index, length: word.length, matched };
  });
};
