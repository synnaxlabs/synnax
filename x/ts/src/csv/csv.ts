// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * formatValue correctly formats the given value into a string that is safe to use as a
 * field in a CSV file. A text field that starts with =, +, -, @, a tab, or a carriage
 * return, and is not only a decimal number, gets a leading ' and quotes, so a
 * spreadsheet does not run it as a formula.
 * @returns The string to use as a field in a CSV file.
 */
export const formatValue = (value: unknown): string => {
  switch (typeof value) {
    case "bigint":
    case "number":
      return value.toString();
    case "boolean":
      return value ? "1" : "0";
    case "undefined":
      return "";
    case "string":
    case "symbol":
    case "function":
      return maybeEscapeField(value.toString());
    case "object":
      if (value == null) return "";
      return maybeEscapeField(JSON.stringify(value));
  }
};

const QUOTE_REGEX = /["\t,\r\n]|^\s|\s$/;

const FORMULA_REGEX = /^[=+\-@\t\r]/;

const NUMBER_REGEX = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;

// A field that already starts with ' also gets the guard when formula text follows its
// leading ' characters, so removeFormulaGuard gives back the original field.
const needsFormulaGuard = (field: string): boolean => {
  const bare = field.replace(/^'+/, "");
  return FORMULA_REGEX.test(bare) && !NUMBER_REGEX.test(bare);
};

const quoteField = (field: string): string => `"${field.replace(/"/g, '""')}"`;

const maybeEscapeField = (field: string): string => {
  if (needsFormulaGuard(field)) return quoteField(`'${field}`);
  if (!QUOTE_REGEX.test(field)) return field;
  return quoteField(field);
};

/**
 * Removes the leading ' that formatValue puts before a text field that a spreadsheet
 * would run as a formula.
 * @returns the field as it was before formatValue, or the field as is when it has no
 * such '.
 */
export const removeFormulaGuard = (field: string): string =>
  field.startsWith("'") && needsFormulaGuard(field.slice(1)) ? field.slice(1) : field;

const TAB = "\t";

const isLineBreak = (char: string): boolean => char === "\n" || char === "\r";

const skipSpaces = (data: string, start: number): number => {
  let i = start;
  while (data.charAt(i) === " ") i++;
  return i;
};

// Where the quote at open closes, or -1 when that quote is text. A spreadsheet copies
// an inch mark with no quotes round its cell, so a quote opens a field only when the
// closing one ends it.
const closingQuoteOf = (data: string, open: number, delimiters: string): number => {
  for (let i = open + 1; i < data.length; i++) {
    if (data.charAt(i) !== '"') continue;
    if (data.charAt(i + 1) === '"') {
      i++;
      continue;
    }
    const after = data.charAt(skipSpaces(data, i + 1));
    // Past the end, the character is empty, which every string includes.
    return delimiters.includes(after) || isLineBreak(after) ? i : -1;
  }
  return -1;
};

const delimiterOf = (data: string): string => {
  let isStart = true;
  for (let i = 0; i < data.length; i++) {
    const char = data.charAt(i);
    if (char === TAB) return TAB;
    if (isStart && char === '"') i = Math.max(i, closingQuoteOf(data, i, `${TAB},`));
    isStart = char === "," || isLineBreak(char) || (isStart && char === " ");
  }
  return ",";
};

export interface ParseBlockOptions {
  /**
   * What splits the fields of a row. By default a tab when the block holds one outside
   * a quoted field, otherwise a comma, so the fields of a spreadsheet keep their
   * commas.
   */
  delimiter?: string;
  /** Whether a row with only empty fields keeps its place. */
  keepEmptyRows?: boolean;
}

/**
 * Parses a headerless delimited block, the form a spreadsheet puts on the clipboard,
 * into rows of fields. A quoted field keeps its delimiters, its newlines, and its
 * spaces, and doubled quotes unescape. A quote inside a field, or one that nothing
 * closes at the end of the field, is text. Spaces outside the quotes of a field drop.
 * @returns One entry per row, each holding the row's fields. Ragged rows stay ragged.
 * The line break at the end of the block makes no row.
 */
export const parseBlock = (
  data: string,
  { delimiter = delimiterOf(data), keepEmptyRows = false }: ParseBlockOptions = {},
): string[][] => {
  const rows: string[][] = [];
  let i = 0;
  const readField = (): string => {
    const open = skipSpaces(data, i);
    const close =
      data.charAt(open) === '"' ? closingQuoteOf(data, open, delimiter) : -1;
    if (close !== -1) {
      i = skipSpaces(data, close + 1);
      return data.slice(open + 1, close).replaceAll('""', '"');
    }
    const start = i;
    while (
      i < data.length &&
      data.charAt(i) !== delimiter &&
      !isLineBreak(data.charAt(i))
    )
      i++;
    return data.slice(start, i).trim();
  };
  while (i < data.length) {
    const fields = [readField()];
    while (data.charAt(i) === delimiter) {
      i++;
      fields.push(readField());
    }
    i += data.startsWith("\r\n", i) ? 2 : 1;
    if (keepEmptyRows || fields.some((field) => field.length > 0)) rows.push(fields);
  }
  return rows;
};

/**
 * Formats rows of values into a tab delimited block, the form a spreadsheet reads from
 * the clipboard. Fields holding a delimiter, a quote, or a newline are quoted.
 */
export const formatBlock = (rows: unknown[][]): string =>
  rows.map((row) => row.map(formatValue).join(TAB)).join("\n");
