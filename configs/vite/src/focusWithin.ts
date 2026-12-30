// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Plugin, Rule } from "postcss";
import parser, { type Node, type Pseudo } from "postcss-selector-parser";

const FOCUS_WITHIN = /:focus-within/;
const KEYS = new Set(["class", "id", "tag"]);

const isKeyed = (nodes: Node[]): boolean => nodes.some(({ type }) => KEYS.has(type));

const isCompound = (nodes: Node[]): boolean =>
  nodes.every(({ type }) => type !== "combinator");

const findClass = (pseudo: Pseudo): Node | undefined => {
  let node = pseudo.prev();
  while (node != null && !["class", "combinator"].includes(node.type))
    node = node.prev();
  return node?.type === "class" ? node : undefined;
};

// Moves the class of `.a:not(:focus-within)` inside the parentheses. `:where` holds its
// old place at no specificity, so the selector matches and ranks as before.
const keyArguments = parser((root) =>
  root.walkPseudos((pseudo) => {
    if (pseudo.value !== ":is" && pseudo.value !== ":not") return;
    const args = pseudo.nodes.map(({ nodes }) => nodes);
    if (!args.some((arg) => FOCUS_WITHIN.test(arg.join("")) && !isKeyed(arg))) return;
    const name = findClass(pseudo);
    if (name == null || !args.every(isCompound)) return;
    pseudo.nodes.forEach((arg) => arg.append(name.clone({ spaces: {} })));
    const held = parser.selector({ value: "", nodes: [name.clone({ spaces: {} })] });
    name.replaceWith(
      parser.pseudo({ value: ":where", nodes: [held], spaces: name.spaces }),
    );
  }),
);

// Moves `.b { &:focus-within {} }` up to `.b:focus-within {}`, at the same place in the
// order.
const hoist = (rule: Rule): boolean => {
  const { parent } = rule;
  if (parent?.type !== "rule") return false;
  const { selector, selectors } = parent;
  if (selectors.length > 1) return false;
  if (!rule.selectors.every((s) => s.lastIndexOf("&") === 0)) return false;
  const rest = parent.clone({ nodes: [] });
  rest.append(parent.nodes.slice(parent.index(rule) + 1));
  rule.selectors = rule.selectors.map((s) => selector + s.slice(1));
  parent.after(rule);
  if (rest.nodes.length > 0) rule.after(rest);
  return true;
};

/**
 * Rewrites each `:focus-within` that has no class beside it, so the browser can tell
 * which elements a focus change affects. WebKit restyles the whole document on each
 * focus change if one stylesheet holds such a selector. The rules keep their matches,
 * specificity, and order.
 */
export const focusWithin = (): Plugin => ({
  postcssPlugin: "focus-within",
  Once: (root) => {
    const rules: Rule[] = [];
    root.walkRules(FOCUS_WITHIN, (rule) => void rules.push(rule));
    rules.forEach((rule) => {
      rule.selector = keyArguments.processSync(rule.selector);
      while (hoist(rule));
    });
  },
});
