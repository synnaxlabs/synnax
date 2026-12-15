// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useEffect, useRef, useSyncExternalStore } from "react";

interface Memo<Snapshot, Selection> {
  getSnapshot: () => Snapshot;
  selector: (snapshot: Snapshot) => Selection;
  isEqual?: (a: Selection, b: Selection) => boolean;
  getSelection: () => Selection;
}

/**
 * Like `useSyncExternalStore`, but returns `selector` applied to the snapshot. The
 * selection reruns only when the snapshot changes, and a selection that `isEqual`
 * accepts keeps the previous one, so the component does not render again.
 */
export const useSyncExternalStoreWithSelector = <Snapshot, Selection>(
  subscribe: (onStoreChange: () => void) => () => void,
  getSnapshot: () => Snapshot,
  selector: (snapshot: Snapshot) => Selection,
  isEqual?: (a: Selection, b: Selection) => boolean,
): Selection => {
  "use no memo"; // Keeps its own cache in refs read in render.
  const committed = useRef<{ value: Selection } | null>(null);
  const memo = useRef<Memo<Snapshot, Selection> | null>(null);
  /* eslint-disable synnax/react-compiler */
  let current = memo.current;
  if (
    current?.getSnapshot !== getSnapshot ||
    current.selector !== selector ||
    current.isEqual !== isEqual
  ) {
    let cached: { snapshot: Snapshot; value: Selection } | null = null;
    const getSelection = (): Selection => {
      const snapshot = getSnapshot();
      if (cached != null && Object.is(cached.snapshot, snapshot)) return cached.value;
      let value = selector(snapshot);
      const prev = cached ?? committed.current;
      if (prev != null && isEqual?.(prev.value, value) === true) value = prev.value;
      cached = { snapshot, value };
      return value;
    };
    current = { getSnapshot, selector, isEqual, getSelection };
    memo.current = current;
  }
  const value = useSyncExternalStore(subscribe, current.getSelection);
  /* eslint-enable synnax/react-compiler */
  // Only a committed selection may be kept, since React can discard a render.
  useEffect(() => {
    committed.current = { value };
  }, [value]);
  return value;
};
