// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Plugin, Rule } from "postcss";
import parser, { type Node } from "postcss-selector-parser";

// A focus or a press gives these to every ancestor too, up to the root of the document.
const STATES = [":focus-within", ":active"];
// Each applies its arguments to the element that it is on.
const SAME_ELEMENT = [":is", ":not", ":where"];
const KEYS = ["class", "id", "tag"];

/** @returns the parts of the selector that apply to the same element as the node. */
const compoundOf = (node: Node): Node[] => {
  const nodes = node.parent?.nodes ?? [];
  const index = nodes.indexOf(node);
  const start = nodes.slice(0, index).findLastIndex(parser.isCombinator) + 1;
  const length = nodes.slice(index).findIndex(parser.isCombinator);
  return nodes.slice(start, length === -1 ? undefined : index + length);
};

// A class that the rule asks of the element that the node applies to.
const findClass = (node: Node, rule: Rule): string | undefined => {
  const compound = compoundOf(node);
  // A state after a pseudo-element is the state of that part, which has no class.
  if (compound.some(parser.isPseudoElement)) return undefined;
  const name = compound.find(parser.isClassName);
  if (name != null) return name.toString().trim();
  if (compound.some(parser.isNesting) && rule.parent?.type === "rule") {
    const { nodes } = parser().astSync(rule.parent.selector);
    return nodes.length === 1 ? findClass(nodes[0].last, rule.parent) : undefined;
  }
  const outer = node.parent?.parent;
  if (!parser.isPseudo(outer) || !SAME_ELEMENT.includes(outer.value)) return undefined;
  return compound.at(-1) === node.parent?.last ? findClass(outer, rule) : undefined;
};

/**
 * Puts a class beside each `:focus-within` and `:active` that has none, so the browser
 * can tell which elements a focus or a press affects. If a stylesheet holds such a
 * selector before a combinator, WebKit restyles the whole document each time. The
 * element must already have the class, so each rule keeps its matches, specificity, and
 * order.
 */
export const stateClasses = (): Plugin => ({
  postcssPlugin: "state-classes",
  Once: (root) => {
    root.walkRules(/:(focus-within|active)/, (rule) => {
      rule.selector = parser((selectors) => {
        selectors.walkPseudos((state) => {
          if (!STATES.includes(state.value)) return;
          if (compoundOf(state).some(({ type }) => KEYS.includes(type))) return;
          const name = findClass(state, rule);
          if (name == null) return;
          // `:where` adds no specificity, so the class before it counts for the state.
          state.value = `${name}:where(${state.value}${name})`;
        });
      }).processSync(rule.selector);
    });
  },
});
