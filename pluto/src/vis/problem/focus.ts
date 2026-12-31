// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { use, useLayoutEffect, useSyncExternalStore } from "react";

import { StoreContext } from "@/vis/problem/report";

/** Keeps only the given parts bright, such as those of one cause. Null keeps all. */
export const useFocus = (parts: ReadonlySet<string> | null): void => {
  const store = use(StoreContext);
  useLayoutEffect(() => store?.setFocus(parts), [store, parts]);
  // Apart, so a move from one cause to the next never brings every part back between.
  useLayoutEffect(() => () => store?.setFocus(null), [store]);
};

const subscribeNone = (): (() => void) => () => {};

/** @returns the keys of the only parts that stay bright, or null while all do. */
export const useFocused = (): ReadonlySet<string> | null => {
  const store = use(StoreContext);
  return useSyncExternalStore(
    store?.subscribeFocus ?? subscribeNone,
    () => store?.getFocus() ?? null,
  );
};

/** @returns whether the part fades, as the focus is on others. */
export const useIsFaded = (key: string): boolean => {
  const store = use(StoreContext);
  return useSyncExternalStore(
    store?.subscribeFocus ?? subscribeNone,
    () => store?.getFocus()?.has(key) === false,
  );
};
