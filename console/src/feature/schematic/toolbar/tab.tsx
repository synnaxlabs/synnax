// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { MultiEdit } from "@/platform/multiedit";

/** The fields that each kind of element declares. */
export const FIELDS = MultiEdit.fieldsByVariant(schematic.ELEMENT_CONFIG_SCHEMAS);

/** @returns whether any of the configs declares the field. */
export const declares = (
  configs: Map<string, Schematic.ElementConfig>,
  field: string,
): boolean =>
  [...configs.values()].some((c) => FIELDS.get(c.variant)?.has(field) === true);

/** The props of a Properties tab for several elements. */
export interface TabProps {
  /** The configs that the tab edits: the selection without members of locked groups. */
  configs: Map<string, Schematic.ElementConfig>;
  /** How many elements the selection holds, not counting group boxes. */
  total: number;
}

/** @returns how many elements the selection holds, not counting group boxes. */
export const totalOf = (configs: Map<string, Schematic.ElementConfig>): number =>
  [...configs.values()].filter((c) => c.variant !== Schematic.Node.GroupBox.VARIANT)
    .length;

/** @returns a function that applies edits to configs as one undo step. */
export const useChange = (): ((updates: schematic.SetChangedArgs[]) => void) => {
  const dispatch = Schematic.useSingleDispatch();
  return (updates) => {
    const actions = updates.flatMap(schematic.setChanged);
    if (actions.length > 0) dispatch(actions);
  };
};

/** @returns a selection that edits the configs as one undo step. */
export const useSelection = (
  configs: Map<string, Schematic.ElementConfig>,
): MultiEdit.Selection<Schematic.ElementConfig> =>
  MultiEdit.selection({ configs, fields: FIELDS, onChange: useChange() });

export interface ReachProps {
  /** How many elements the section edits. */
  count: number;
  total: number;
}

/** Tells how many of the selected elements a section edits, when not all of them. */
export const Reach = ({ count, total }: ReachProps): ReactElement | null =>
  count < total ? (
    <Text.Text level="small" color={9}>
      {count} of {total}
    </Text.Text>
  ) : null;
