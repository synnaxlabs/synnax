// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Token types that share a color read as one group in the editor.
const COLORS = {
  text: { dark: "#dadada", light: "#292929" },
  comment: { dark: "#5C6370", light: "#9DA5B4" },
  keyword: { dark: "#CC255F", light: "#B92048" },
  body: { dark: "#9E49FF", light: "#903AFF" },
  function: { dark: "#556BF8", light: "#3774D0" },
  type: { dark: "#4EC9B0", light: "#0D8E7A" },
  channel: { dark: "#61AFEF", light: "#0082CE" },
  constant: { dark: "#98C379", light: "#009900" },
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
  bodyVariable: { ...COLORS.body, scopes: [] },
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
