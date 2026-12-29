// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Token, tokens } from "@synnaxlabs/arc";
import {
  type BundledLanguage,
  createCssVariablesTheme,
  createHighlighter,
  type LanguageRegistration,
  type ShikiTransformer,
  splitTokens,
} from "shiki";

/** The Console's Arc colors that are too faint in the code of a page, made readable. */
const READABLE: Record<string, string> = {
  [tokens.keyword.dark]: "#e5508a",
  [tokens.sequence.dark]: "#ad66ff",
  [tokens.function.light]: "#2f66ba",
  [tokens.type.light]: "#0b7a69",
  [tokens.channel.light]: "#0070b1",
  [tokens.string.light]: "#008000",
};

const readable = (hex: string): string => READABLE[hex] ?? hex;

/** The CSS color of an Arc token in the light and dark themes. */
export const color = ({ light, dark }: Token): string =>
  `light-dark(${readable(light)}, ${readable(dark)})`;

// The scope of a comment is common to all languages, so CSS sets its color.
const { comment: _, ...arcTokens } = tokens;
const arcRules = Object.values(arcTokens).flatMap((token) =>
  token.scopes.map((scope) => ({ scope, settings: { foreground: color(token) } })),
);

/**
 * Astro's css-variables theme, extended with the Arc colors of the Console. Arc scopes
 * end in `.arc`, so the added rules outrank the generic ones and reach no other
 * language, except `constant.numeric`, which colors the numbers of every language.
 * `light-dark()` needs `color-scheme` on the root element.
 */
export const theme = createCssVariablesTheme({ variablePrefix: "--astro-code-" });
theme.tokenColors = [...(theme.tokenColors ?? []), ...arcRules];

const VARIABLE_COLOR = color(tokens.variable);
const ROLES = { channels: color(tokens.channel), bodies: color(tokens.sequence) };
const ROLES_META = new RegExp(`(${Object.keys(ROLES).join("|")})="([^"]*)"`, "g");

/**
 * Colors the identifiers in a fence's `channels="a, b"` metadata as channels, and those
 * in `bodies="c, d"` as stage or sequence names.
 */
export const symbols: ShikiTransformer = {
  name: "arc-symbols",
  tokens(lines) {
    const raw: string = this.options.meta?.__raw ?? "";
    const declared = new Map<string, string>();
    for (const [, role, names] of raw.matchAll(ROLES_META))
      names
        .split(",")
        .map((name) => name.trim())
        .filter(Boolean)
        .forEach((name) => declared.set(name, ROLES[role as keyof typeof ROLES]));
    if (declared.size === 0) return;
    // Shiki merges runs of same-colored tokens, so `a=pressure_1` arrives whole. Split
    // it at every declared name.
    const pattern = new RegExp(`\\b(?:${[...declared.keys()].join("|")})\\b`, "g");
    const breaks = [...this.source.matchAll(pattern)].flatMap(({ 0: name, index }) => [
      index,
      index + name.length,
    ]);
    const split = splitTokens(lines, breaks);
    split.forEach((line) =>
      line.forEach((token) => {
        // A name inside a string or comment keeps that color.
        if (token.color !== VARIABLE_COLOR) return;
        const role = declared.get(token.content);
        if (role != null) token.color = role;
      }),
    );
    return split;
  },
};

/**
 * Loads the given languages and returns a function that renders code in one of them as
 * HTML in the Synnax theme.
 *
 * @throws {Error} if Shiki cannot load one of the languages.
 */
export const highlighter = async (
  langs: (BundledLanguage | LanguageRegistration)[],
): Promise<(code: string, lang: string) => string> => {
  const h = await createHighlighter({ themes: [theme], langs });
  return (code, lang) => h.codeToHtml(code, { lang, theme });
};
