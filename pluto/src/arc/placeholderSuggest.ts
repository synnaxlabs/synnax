// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Code } from "@/code";

// monaco-vscode-api ignores `tokenTypes` in language config, so the parent
// `string.quoted.*.arc` scope suppresses the popup inside `{...}`. The scan reads
// tokens from the start of the buffer, as the Arc lexer does, so it knows whether a
// quote opens a string or closes one. Comments, channel paths, and identifiers are
// tokens too, so a quote or an `f` inside them does not start a string.
const TOKEN_RE =
  /\/\/[^\r\n]*|\/\*[\s\S]*?(?:\*\/|$)|'(?:\\[\s\S]|[^'\\\r\n])*'?|(rf|fr|f|r)?(?:"((?:\\[\s\S]|[^"\\\r\n])*)("?)|`((?:\\[\s\S]|[^`\\])*)(`?))|\w+|[\s\S]/y;
// A run of braces opens a placeholder only when its length is odd, since each `{{` is
// a literal-brace escape.
const OPEN_PLACEHOLDER_RE = /(?<!\{)(?:\{\{)*\{(?!\{)[^}]*$/;
const WORD_CHAR_RE = /^\w$/;

const inOpenPlaceholder = (buffer: string): boolean => {
  const tokens = new RegExp(TOKEN_RE);
  let match: RegExpExecArray | null = null;
  while (tokens.lastIndex < buffer.length) match = tokens.exec(buffer);
  if (match == null) return false;
  const [, prefix, quotedBody, quoteClose, backtickBody, backtickClose] = match;
  if (prefix == null || !prefix.includes("f")) return false;
  const body = quotedBody ?? backtickBody;
  const closed = (quoteClose ?? backtickClose) !== "";
  return !closed && OPEN_PLACEHOLDER_RE.test(body);
};

export const shouldTriggerSuggestion = (
  bufferBeforeCaret: string,
  typedChar: string,
): boolean => WORD_CHAR_RE.test(typedChar) && inOpenPlaceholder(bufferBeforeCaret);

export const triggerSuggestInPlaceholders: Code.EditorExtension = (editor) =>
  editor.onDidChangeModelContent((e) => {
    const ch = e.changes[0];
    if (e.changes.length !== 1 || ch.rangeLength !== 0) return;
    const model = editor.getModel();
    const pos = editor.getPosition();
    if (model == null || pos == null) return;
    const buffer = model.getValue().slice(0, model.getOffsetAt(pos));
    if (shouldTriggerSuggestion(buffer, ch.text))
      editor.trigger("arc.placeholderSuggest", "editor.action.triggerSuggest", {
        auto: true,
      });
  });

export const EXTENSIONS: Code.EditorExtension[] = [triggerSuggestInPlaceholders];
