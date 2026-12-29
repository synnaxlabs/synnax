// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

/** The fields that say what text the label of a node or a line draws. */
type Texted = Pick<schematic.LabelConfig, "text" | "hidden">;

/**
 * @returns the text that the label of an element draws: its own text, or the name of
 * the element when it has none. A hidden label draws none.
 */
export const drawnText = ({ text, hidden }: Texted, name: string): string =>
  hidden ? "" : text || name;

/** How a node or a line takes an edit of the text that its label draws. */
export interface TextHandlers<L extends Texted> {
  onChange: (next: { label: L }) => void;
  onNameChange: (name: string) => void;
}

/**
 * Writes an edit of the text that a label draws to where that text comes from: the
 * label's own text, or the name of the element when the label has none.
 */
export const writeText = <L extends Texted>(
  label: L,
  text: string,
  { onChange, onNameChange }: TextHandlers<L>,
): void => {
  if (label.text === "") onNameChange(text);
  else onChange({ label: { ...label, text } });
};
