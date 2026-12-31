// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// A longer group of digits is an ID, not a count, and a number cannot hold it exactly.
const DIGITS = /(?<!\d)(\d{1,15})(?!\d)/;
const NUMBER = /^-?\d+(\.\d+)?$/;

/** The texts along the direction of a fill. A null has no text to continue. */
export type Line = readonly (string | null)[];

interface Name {
  /** The words between the numbers. */
  words: string[];
  numbers: string[];
}

const parse = (text: string): Name => {
  const parts = text.split(DIGITS);
  return {
    words: parts.filter((_, i) => i % 2 === 0),
    numbers: parts.filter((_, i) => i % 2 === 1),
  };
};

const hasSameWords = (a: Name, b: Name): boolean =>
  a.words.length === b.words.length && a.words.every((word, i) => word === b.words[i]);

/** @returns the step from each value to the next, or null when it changes. */
const evenStep = (values: number[]): number | null => {
  const step = values[1] - values[0];
  return values.every((v, i) => i === 0 || v - values[i - 1] === step) ? step : null;
};

const isPadded = (digits: string): boolean => digits.startsWith("0");

// guessesAfter is namesAfter with a null for each name that would go below zero.
const guessesAfter = (line: Line, index: number, cycle: number): (string | null)[] => {
  const text = line[index];
  if (text == null) return [];
  const own = parse(text);
  const { words, numbers } = own;
  if (numbers.length === 0) return [text];
  const alike = line.flatMap((other) => {
    const name = other == null ? null : parse(other);
    return name != null && hasSameWords(name, own) ? [name] : [];
  });
  const write = (offsets: number[]): string | null => {
    const next = numbers.map((digits, i) => Number(digits) + offsets[i]);
    if (next.some((n) => n < 0)) return null;
    const padded = next.map((n, i) => {
      const widths = alike.map(({ numbers }) => numbers[i]).filter(isPadded);
      return String(n).padStart(Math.max(0, ...widths.map((w) => w.length)), "0");
    });
    return words.map((word, i) => word + (padded[i] ?? "")).join("");
  };
  if (alike.length === 1)
    return numbers.map((_, i) => write(numbers.map((_, j) => (i === j ? cycle : 0))));
  const steps = numbers.map((_, i) =>
    evenStep(alike.map(({ numbers }) => Number(numbers[i]))),
  );
  if (steps.some((step) => step == null)) return [text];
  return [write(steps.map((step) => (step ?? 0) * alike.length * cycle))];
};

/**
 * @returns the names that can come after the one at index, when the line repeats cycle
 * more times. A negative cycle goes the other way. Names with the same words around
 * their numbers continue with the step between them. A lone name counts one number up,
 * so it has a name for each of its numbers. A name with no number, or with an uneven
 * step, repeats. No number goes below zero.
 */
export const namesAfter = (line: Line, index: number, cycle: number): string[] =>
  guessesAfter(line, index, cycle).filter((name) => name != null);

const decimalsOf = (text: string): number => text.split(".")[1]?.length ?? 0;

/**
 * @returns the text that comes after the one at index, when the line repeats cycle more
 * times. Numbers keep their step, and a lone number repeats, as in a spreadsheet. Any
 * other text continues as {@link namesAfter} does. A lone one counts its last number,
 * and repeats when that number would go below zero.
 */
export const textAfter = (line: Line, index: number, cycle: number): string => {
  const text = line[index];
  if (text == null) return "";
  if (!NUMBER.test(text)) return guessesAfter(line, index, cycle).at(-1) ?? text;
  const numbers = line.filter((t): t is string => t != null && NUMBER.test(t));
  const decimals = Math.max(...numbers.map(decimalsOf));
  const scale = 10 ** decimals;
  // Whole numbers compare exactly, which 0.1 and 0.2 do not.
  const scaled = numbers.map((n) => Math.round(Number(n) * scale));
  const step = numbers.length === 1 ? null : evenStep(scaled);
  if (step == null || step === 0) return text;
  const next = Math.round(Number(text) * scale) + step * numbers.length * cycle;
  return (next / scale).toFixed(decimals);
};
