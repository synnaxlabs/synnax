// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Element, Root } from "hast";

/** @returns every element under node, in document order. */
export const elements = (node: Root | Element): Element[] =>
  node.children.flatMap((child) =>
    child.type === "element" ? [child, ...elements(child)] : [],
  );

/** @returns the text under node as it is in the tree. */
export const rawText = (node: Element): string =>
  node.children
    .map((child) =>
      child.type === "text"
        ? child.value
        : child.type === "element"
          ? rawText(child)
          : "",
    )
    .join("");

/** @returns the text under node, with each run of white space as one space, trimmed. */
export const text = (node: Element): string =>
  rawText(node).replace(/\s+/g, " ").trim();

/** @returns whether node has the class. */
export const hasClass = (node: Element, name: string): boolean => {
  const { className } = node.properties;
  return Array.isArray(className) && className.includes(name);
};

/** @returns every element under node that has the class. */
export const withClass = (node: Root | Element, name: string): Element[] =>
  elements(node).filter((el) => hasClass(el, name));
