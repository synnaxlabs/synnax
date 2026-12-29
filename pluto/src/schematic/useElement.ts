// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";

import { type ElementConfig, renameElement } from "@/schematic/element";
import {
  useElementConfig,
  useElementName,
  useSingleDispatch,
} from "@/schematic/queries";

export interface UseElementReturn<C extends ElementConfig> {
  /** Undefined for a moment when the element goes away, before React Flow drops it. */
  config: C | undefined;
  name: string;
  onConfigChange: (config: Partial<C>) => void;
  onNameChange: (name: string) => void;
}

/** useElement reads one node or line of the schematic in scope and edits it. */
export const useElement = <C extends ElementConfig>(
  field: schematic.ElementField,
  key: string,
): UseElementReturn<C> => {
  const config = useElementConfig({ elKey: key });
  const name = useElementName({ elKey: key });
  const dispatch = useSingleDispatch();
  // A change merges into the latest config, not the one of this render, so two changes
  // in one tick both land.
  const configRef = useSyncedRef(config);
  return {
    config: config as C | undefined,
    name,
    onConfigChange: (partial) => {
      const base = configRef.current;
      if (base == null) return;
      dispatch(schematic.setChanged({ key, base, next: { ...base, ...partial } }));
    },
    onNameChange: (next) => dispatch(renameElement(field, key, next)),
  };
};
