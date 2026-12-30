// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

/** The name of the node or the line that a properties form edits. */
export interface Named {
  name: string;
  onNameChange: (name: string) => void;
}

const [Context, useContext] = context.create<Named>({
  defaultValue: { name: "", onNameChange: () => {} },
  displayName: "Schematic.Node.Label.NameContext",
});

/**
 * NameProvider gives a properties form the name of the element that it edits. The name
 * is not a part of the config, which is all that the form holds.
 */
export const NameProvider = Context;

/** @returns the name that the form edits, and an empty one outside a NameProvider. */
export const useNamed = (): Named => useContext();

/** @returns the name that the form edits, or the fallback when it is blank. */
export const useDraftName = (fallback: string): string =>
  useNamed().name.trim() || fallback;
