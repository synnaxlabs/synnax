// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { xy } from "@synnaxlabs/x";
import { useSyncExternalStore } from "react";

import type { Line } from "@/schematic/edge/common/lines/layout";
import type { Store } from "@/schematic/edge/common/lines/store";

export const [Context, useStore] = context.create<Store>({
  displayName: "Lines.Context",
  providerName: "Schematic.Diagram",
});

/** useLine returns the drawn line of an edge, or undefined before it is laid out. */
export const useLine = (key: string): Line | undefined => {
  const store = useStore("Lines.useLine");
  return useSyncExternalStore(store.subscribe, () => store.line(key));
};

/** useMeet returns where the lines at a junction or a line part meet, from its
 * center. */
export const useMeet = (key: string): xy.XY | undefined => {
  const store = useStore("Lines.useMeet");
  return useSyncExternalStore(store.subscribe, () => store.meet(key));
};

/** useHot returns true while the junction with key is under the pointer. */
export const useHot = (key: string): boolean => {
  const store = useStore("Lines.useHot");
  return useSyncExternalStore(store.subscribeHot, () => store.hot() === key);
};
