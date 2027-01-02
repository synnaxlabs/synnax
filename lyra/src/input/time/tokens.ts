// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HOUR_MS, MINUTE_MS } from "@/input/time/calendar";

type Content =
  | { kind: "word" | "zone" | "mark"; text: string }
  | { kind: "number"; value: number; ordinal: boolean }
  // A time of day with a colon, in milliseconds. A padded one starts with a zero.
  | { kind: "clock"; value: number; padded: boolean }
  // A date in digits. The month counts from 0.
  | { kind: "date"; year: number; month: number; day: number };

/** A piece of a phrase, with its place in the text. */
export type Token = Content & { from: number; to: number };

const readClock = ([
  ,
  hour = "",
  minute,
  second,
  fraction,
]: string[]): Content | null => {
  if (Number(hour) > 23 || Number(minute) > 59 || Number(second ?? 0) > 59) return null;
  const seconds = Number(second ?? 0) * 1000 + Number((fraction ?? "").padEnd(3, "0"));
  const value = Number(hour) * HOUR_MS + Number(minute) * MINUTE_MS + seconds;
  return { kind: "clock", value, padded: hour.startsWith("0") };
};

// `3/5/2026` is March 5 or May 3 by region, so only a day after the 12th is read.
const readShortDate = ([, a, , b, year]: string[]): Content | null => {
  const [first, second] = [Number(a), Number(b)];
  if (first <= 12 && second <= 12 && first !== second) return null;
  const [month, day] = first > 12 ? [second, first] : [first, second];
  return { kind: "date", year: Number(year), month: month - 1, day };
};

// `Ms` is megaseconds, so it keeps its case and matches no unit of the phrases.
const readWord = ([text]: RegExpExecArray): Content => ({
  kind: "word",
  text: text === "Ms" ? text : text.toLowerCase(),
});

// The first one that reads the text at a place takes it.
const LEXEMES: [RegExp, (match: RegExpExecArray) => Content | null][] = [
  [
    /[a-z]+(?:\/[a-z]+(?:[_-][a-z]+)*)+(?:[+-]\d{1,2})?/iy,
    ([text]) => ({ kind: "zone", text: text.toLowerCase() }),
  ],
  [
    /(\d{4})([-/])(\d{1,2})\2(\d{1,2})(?![\dt])/iy,
    ([, year, , month, day]) => ({
      kind: "date",
      year: Number(year),
      month: Number(month) - 1,
      day: Number(day),
    }),
  ],
  [/(\d{1,2})([-/])(\d{1,2})\2(\d{4})(?!\d)/y, readShortDate],
  [/(\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?(?![\d:.])/y, readClock],
  [
    /(\d+(?:\.\d+)?|\.\d+)(st|nd|rd|th)?/iy,
    ([, value, suffix]) => ({
      kind: "number",
      value: Number(value),
      ordinal: suffix != null,
    }),
  ],
  [
    /([ap])\.m\.?/iy,
    ([, half = ""]) => ({ kind: "word", text: `${half.toLowerCase()}m` }),
  ],
  [/[a-z][a-z']*/iy, readWord],
  [/\S/y, ([text]) => ({ kind: "mark", text })],
];

// A comma only separates, so it reads as a space.
const SPACE_RE = /[\s,]*/y;

/** Splits a phrase into tokens. It never fails: an unknown character is a mark. */
export const tokenize = (text: string): Token[] => {
  const tokens: Token[] = [];
  let from = 0;
  const skipSpace = (): void => {
    SPACE_RE.lastIndex = from;
    from += SPACE_RE.exec(text)?.[0].length ?? 0;
  };
  skipSpace();
  while (from < text.length)
    for (const [pattern, read] of LEXEMES) {
      pattern.lastIndex = from;
      const match = pattern.exec(text);
      if (match == null) continue;
      const content = read(match);
      if (content == null) continue;
      const to = from + match[0].length;
      tokens.push({ ...content, from, to });
      from = to;
      skipSpace();
      break;
    }
  return tokens;
};

/** Walks the tokens. A reader takes what it understands or leaves the cursor alone. */
export class Cursor {
  private index = 0;

  constructor(private readonly tokens: Token[]) {}

  get done(): boolean {
    return this.index === this.tokens.length;
  }

  /** Runs `read`, and steps back when it gives null. */
  attempt<T>(read: (cursor: Cursor) => T | null): T | null {
    const { index } = this;
    const value = read(this);
    if (value == null) this.index = index;
    return value;
  }

  /** Takes the next token when it is of this kind. */
  token<K extends Token["kind"]>(kind: K): Extract<Token, { kind: K }> | null {
    const token = this.tokens[this.index];
    if (token?.kind !== kind) return null;
    this.index++;
    return token as Extract<Token, { kind: K }>;
  }

  /** Takes the next token when it is one of these words or marks. */
  word(...options: string[]): string | null {
    const token = this.tokens[this.index];
    if (token == null || !("text" in token) || !options.includes(token.text))
      return null;
    this.index++;
    return token.text;
  }

  /** Takes all the words of `phrase`, or none of them. */
  words(phrase: string): boolean {
    const read = this.attempt((c) =>
      phrase.split(" ").every((word) => c.word(word) != null) ? true : null,
    );
    return read != null;
  }

  /** Takes the next word when `table` has it. */
  lookup<T>(table: Record<string, T>): T | null {
    const token = this.tokens[this.index];
    if (token?.kind !== "word" || !Object.hasOwn(table, token.text)) return null;
    this.index++;
    return table[token.text] ?? null;
  }

  /** Takes a whole number between the bounds, such as `17`. */
  integer(min: number, max: number): number | null {
    return this.bounded(min, max, false);
  }

  /** Takes a place in order between the bounds, such as `17th`. */
  ordinal(min: number, max: number): number | null {
    return this.bounded(min, max, true);
  }

  private bounded(min: number, max: number, ordinal: boolean): number | null {
    const token = this.tokens[this.index];
    if (token?.kind !== "number" || token.ordinal !== ordinal) return null;
    const { value } = token;
    if (!Number.isInteger(value) || value < min || value > max) return null;
    this.index++;
    return value;
  }

  /** Looks at the tokens that are left, up to `count` of them. */
  peek(count: number): Token[] {
    return this.tokens.slice(this.index, this.index + count);
  }

  /** Takes `count` tokens, or every one that is left. */
  take(count: number = this.tokens.length): Token[] {
    const tokens = this.peek(count);
    this.index += tokens.length;
    return tokens;
  }
}

/** Reads the tokens with the first reader that understands every one of them. */
export const readAll = <T>(
  tokens: Token[],
  readers: ((cursor: Cursor) => T | null)[],
): T | null => {
  if (tokens.length === 0) return null;
  for (const read of readers) {
    const cursor = new Cursor(tokens);
    const value = read(cursor);
    if (value != null && cursor.done) return value;
  }
  return null;
};
