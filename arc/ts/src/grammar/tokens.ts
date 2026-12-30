// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Token types that share a color read as one group in the editor. Every color reads at
// 4.5:1 on each surface that shows Arc code. A selection in the Console is the hardest.
const COLORS = {
  text: { dark: "#dadada", light: "#292929" },
  comment: { dark: "#b6becd", light: "#535a68" },
  keyword: { dark: "#fea5b6", light: "#b11442" },
  body: { dark: "#d8acff", light: "#7b11e5" },
  function: { dark: "#a8bbfe", light: "#2955b2" },
  type: { dark: "#57d1b7", light: "#006657" },
  channel: { dark: "#61c9fd", light: "#03608a" },
  constant: { dark: "#9fca80", light: "#016901" },
};

/**
 * Colors for every semantic token type the Arc analyzer emits, each paired with the
 * grammar scopes that must render in the same color. Editors color from the semantic
 * tokens and fall back to the scopes while the language server is unavailable; static
 * highlighters have only the scopes.
 */
export const tokens = {
  keyword: {
    ...COLORS.keyword,
    scopes: [
      "keyword.control.arc",
      "keyword.other.arc",
      "keyword.operator.word.arc",
      "constant.language.null.arc",
    ],
  },
  operator: {
    ...COLORS.text,
    scopes: [
      "keyword.operator.arithmetic.arc",
      "keyword.operator.comparison.arc",
      "keyword.operator.assignment.arc",
      "keyword.operator.assignment.compound.arc",
      "keyword.operator.assignment.declare.arc",
      "keyword.operator.channel.arc",
    ],
  },
  statefulVariable: {
    ...COLORS.text,
    scopes: ["keyword.operator.assignment.stateful.arc"],
  },
  edgeConditional: { ...COLORS.keyword, scopes: ["keyword.operator.transition.arc"] },
  edgeContinuous: { ...COLORS.type, scopes: ["keyword.operator.flow.arc"] },
  string: {
    ...COLORS.constant,
    scopes: ["string.quoted.arc", "constant.character.escape.arc"],
  },
  stringPlaceholder: {
    ...COLORS.function,
    scopes: [
      "punctuation.definition.template-expression.begin.arc",
      "punctuation.definition.template-expression.end.arc",
    ],
  },
  number: { ...COLORS.constant, scopes: ["constant.numeric"] },
  boolean: { ...COLORS.constant, scopes: ["constant.language.boolean.arc"] },
  type: {
    ...COLORS.type,
    scopes: ["support.type.primitive.arc", "support.type.composite.arc"],
  },
  channel: { ...COLORS.channel, scopes: ["support.type.channel.arc"] },
  namespace: { ...COLORS.text, scopes: ["entity.name.namespace.arc"] },
  comment: { ...COLORS.comment, scopes: ["comment"] },
  function: {
    ...COLORS.function,
    scopes: [
      "entity.name.function.arc",
      "support.function.builtin.arc",
      "support.function.arc",
      "storage.type.string.arc",
    ],
  },
  stage: {
    ...COLORS.body,
    scopes: ["support.function.builtin.stage.arc", "entity.name.type.stage.arc"],
  },
  sequence: { ...COLORS.body, scopes: ["entity.name.type.sequence.arc"] },
  variable: { ...COLORS.text, scopes: ["variable.other.arc"] },
  channelVariable: { ...COLORS.channel, scopes: [] },
  block: { ...COLORS.text, scopes: [] },
  parameter: { ...COLORS.text, scopes: [] },
  input: { ...COLORS.text, scopes: [] },
  output: { ...COLORS.text, scopes: [] },
  constant: { ...COLORS.constant, scopes: [] },
} as const;

/** SemanticTokenType enumerates the semantic token kinds the Arc analyzer emits. */
export type SemanticTokenType = keyof typeof tokens;

/** Token is the color pair and scope list for a single semantic token type. */
export interface Token {
  dark: string;
  light: string;
  scopes: readonly string[];
}
