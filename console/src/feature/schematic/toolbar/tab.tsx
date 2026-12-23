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
import { unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import { MultiEdit } from "@/platform/multiedit";

/** @returns whether any of the configs declares a field of the tab. */
export const declaresTab = (
  configs: Map<string, Schematic.ElementConfig>,
  tab: keyof typeof Schematic.TAB_FIELDS,
): boolean => {
  const { shared, own }: Schematic.TabFields = Schematic.TAB_FIELDS[tab];
  const tabFields = [...shared, ...own];
  return [...configs.values()].some((c) => {
    const fields = Category.FIELDS.get(c.variant);
    return tabFields.some((f) => fields?.has(f) === true);
  });
};

/** The props of a Properties tab for several elements. */
export interface TabProps {
  /** The configs of the selection, which the tab edits, locked items included. */
  configs: Map<string, Schematic.ElementConfig>;
  /** How many elements the selection holds, not counting group boxes. */
  total: number;
}

/** @returns how many elements the selection holds, not counting group boxes. */
export const totalOf = (configs: Map<string, Schematic.ElementConfig>): number =>
  [...configs.values()].filter((c) => c.variant !== Schematic.Node.GroupBox.VARIANT)
    .length;

/** @returns the specs of the custom symbols that the configs draw, by key. */
export const useSpecOf = (
  configs: Schematic.ElementConfig[],
): Schematic.Node.SpecOf => {
  const keys = unique.unique(
    configs.map(Category.customSymbolOf).filter((key) => key != null),
  );
  const { data } = Schematic.Symbol.useResultMultiple(
    keys.length === 0 ? null : { keys },
  );
  const specs = new Map(data?.map(({ key, data }) => [key, data]));
  return (key) => specs.get(key);
};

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
  MultiEdit.selection({ configs, fields: Category.FIELDS, onChange: useChange() });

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
