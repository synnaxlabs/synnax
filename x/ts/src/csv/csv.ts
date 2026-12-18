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

const FORMULA_PREFIXES = "=+-@\t\r";

const NUMBER_REGEX = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;

const isFormula = (field: string): boolean =>
  field.length > 0 &&
  FORMULA_PREFIXES.includes(field.charAt(0)) &&
  !NUMBER_REGEX.test(field);

// A field that already starts with ' also gets the guard when formula text follows its
// leading ' characters, so removeFormulaGuard gives back the original field.
const needsFormulaGuard = (field: string): boolean =>
  isFormula(field.replace(/^'+/, ""));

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

const delimiterOf = (data: string): string => {
  let quoted = false;
  for (const char of data)
    if (char === '"') quoted = !quoted;
    else if (char === TAB && !quoted) return TAB;
  return ",";
};

/**
 * Parses a headerless delimited block, the form a spreadsheet puts on the clipboard,
 * into rows of fields. With no delimiter given, the block splits on tabs when it holds
 * one outside a quoted field, otherwise on commas, so a spreadsheet's tab-delimited
 * fields survive the commas inside them. A quoted field keeps its delimiters, its
 * newlines, and its spaces, and doubled quotes unescape. Spaces outside the quotes of a
 * field drop.
 * @returns One entry per row, each holding the row's fields. Ragged rows stay ragged;
 * rows holding nothing but empty fields are dropped.
 */
export const parseBlock = (
  data: string,
  delimiter: string = delimiterOf(data),
): string[][] => {
  const rows: string[][] = [];
  let fields: string[] = [];
  let field = "";
  // Where the quoted part of field starts and ends, or -1 when it has none.
  let quoteStart = -1;
  let quoteEnd = -1;
  let quoted = false;
  const addQuoted = (char: string) => {
    if (quoteStart === -1) quoteStart = field.length;
    field += char;
    quoteEnd = field.length;
  };
  const endField = () => {
    fields.push(
      quoteStart === -1
        ? field.trim()
        : field.slice(0, quoteStart).trimStart() +
            field.slice(quoteStart, quoteEnd) +
            field.slice(quoteEnd).trimEnd(),
    );
    field = "";
    quoteStart = -1;
    quoteEnd = -1;
  };
  const endRow = () => {
    endField();
    if (fields.some((f) => f.length > 0)) rows.push(fields);
    fields = [];
  };
  for (let i = 0; i < data.length; i++) {
    const char = data.charAt(i);
    if (quoted && char === '"' && data[i + 1] === '"') {
      addQuoted('"');
      i++;
    } else if (char === '"') quoted = !quoted;
    else if (quoted) addQuoted(char);
    else if (char === delimiter) endField();
    else if (char === "\n") endRow();
    else if (char !== "\r") field += char;
  }
  endRow();
  return rows;
};

/**
 * Formats rows of values into a tab delimited block, the form a spreadsheet reads from
 * the clipboard. Fields holding a delimiter, a quote, or a newline are quoted.
 */
export const formatBlock = (rows: unknown[][]): string =>
  rows.map((row) => row.map(formatValue).join(TAB)).join("\n");
