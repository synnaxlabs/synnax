// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The cases that the page draws, named by the page's query. The driver loads this file
// too, so it imports nothing.

export const CASE_NAMES = [
  "resize",
  "live",
  "hover",
  "pan",
  "values",
  "table",
  "contend",
  "log",
] as const;
export type CaseName = (typeof CASE_NAMES)[number];

/** The cases that draw a plot, at each count of lines. */
export const PLOT_CASES: CaseName[] = ["resize", "live", "hover", "pan"];
export const LINE_COUNTS = [1, 10, 50];

export interface Case {
  name: CaseName;
  /** The number of lines of a plot case. One for other cases. */
  lines: number;
}

const isCaseName = (name: string | null): name is CaseName =>
  CASE_NAMES.some((n) => n === name);

/**
 * @returns the case in a page query, such as "?case=live&lines=10".
 * @throws {Error} if the query names no case.
 */
export const parseCase = (search: string): Case => {
  const params = new URLSearchParams(search);
  const name = params.get("case");
  if (!isCaseName(name)) throw new Error(`no bench case named ${name}`);
  return { name, lines: Number(params.get("lines") ?? 1) };
};

/** @returns the query of the page that runs the case. */
export const queryOf = ({ name, lines }: Case): string =>
  `?case=${name}&lines=${lines}`;

/** @returns a name of the case for reports. */
export const caseLabel = ({ name, lines }: Case): string =>
  PLOT_CASES.includes(name) ? `${name} ${lines} lines` : name;

const LIVE_CASES: CaseName[] = ["live", "values", "table", "contend", "log"];

/** @returns true when the case writes new samples on each tick. */
export const isLive = ({ name }: Case): boolean => LIVE_CASES.includes(name);
