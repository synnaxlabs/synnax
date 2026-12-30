// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/tree/Rules.css";

import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";

/**
 * Goes on the element that holds the items of a list. The {@link Rules} in it show while
 * the pointer or the keyboard focus is in the list.
 */
export const RULED = CSS.B("tree-ruled");

const DEPTH_VARIABLE = CSS.variable("tree-rules-depth");

/** Props for {@link Rules}. */
export interface RulesProps {
  /** How many ancestors the item has. */
  depth: number;
}

/**
 * The lines that tie an item to its ancestors. {@link Item} draws its own. A nested list
 * with its own items puts one in each item, sets `--pluto-tree-rules-step` to its indent
 * and `--pluto-tree-rules-center` to the middle of a caret in it, and takes
 * {@link RULED}.
 */
export const Rules = ({ depth }: RulesProps): ReactElement | null =>
  depth === 0 ? null : (
    <span
      className={CSS.B("tree-rules")}
      style={{ [DEPTH_VARIABLE]: depth } as CSSProperties}
    />
  );
