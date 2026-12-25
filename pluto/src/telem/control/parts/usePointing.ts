// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import { useStore } from "@/telem/control/parts/Provider";
import type { Store } from "@/telem/control/parts/store";

// How long a person points at parts to read that another took them.
const READ = TimeSpan.milliseconds(400);

export interface UsePointingReturn {
  pointing: boolean;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
}

/**
 * Follows the pointer over what shows some parts, and ends their loss once a person had
 * the time to read it.
 * @param parts - The keys of the parts.
 * @param point - Tells the store that the pointer is on the parts, or on none for null.
 */
export const usePointing = (
  parts: string[],
  point: (store: Store, parts: string[] | null) => void,
): UsePointingReturn => {
  const store = useStore();
  const [pointing, setPointing] = useState(false);
  const joined = parts.join(",");
  // The effect also ends the pointing at what goes away under the pointer, which gets
  // no leave event.
  useEffect(() => {
    if (!pointing || store == null) return;
    const keys = joined.split(",");
    const start = TimeStamp.now();
    point(store, keys);
    return () => {
      point(store, null);
      if (TimeStamp.since(start).greaterThan(READ)) store.acknowledge(keys);
    };
  }, [pointing, store, joined, point]);
  return {
    pointing,
    onPointerEnter: () => setPointing(true),
    onPointerLeave: () => setPointing(false),
  };
};
