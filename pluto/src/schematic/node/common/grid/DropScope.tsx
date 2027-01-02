// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { observe } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useEffect,
  useState,
} from "react";

import type { Places } from "@/schematic/node/common/places";

interface Drop {
  nodeKey: string;
  itemKey: string;
  /** to is the side that the item landed on, with the items that it holds. */
  to: Places.Side;
}

const Context = createContext<observe.Observer<Drop> | null>(null);
Context.displayName = "Schematic.Node.Grid.DropScope";

/**
 * DropScope gives a drop on one symbol to the other symbols in it whose items a person
 * can drag, which are the selected ones. A drag is one undo step, so their edits undo
 * together.
 */
export const DropScope = ({ children }: PropsWithChildren): ReactElement => {
  const [drops] = useState(() => new observe.Observer<Drop>());
  return <Context value={drops}>{children}</Context>;
};

/**
 * useDrops calls onDrop for each drop on another symbol, while the symbol listens.
 * @returns a function that tells the other symbols of a drop on this one.
 */
export const useDrops = (
  nodeKey: string,
  listens: boolean,
  onDrop: (itemKey: string, to: Places.Side) => void,
): ((itemKey: string, to: Places.Side) => void) => {
  const drops = use(Context);
  const onDropRef = useSyncedRef(onDrop);
  useEffect(() => {
    if (drops == null || !listens) return;
    return drops.onChange(({ nodeKey: from, itemKey, to }) => {
      if (from !== nodeKey) onDropRef.current(itemKey, to);
    });
  }, [drops, nodeKey, listens, onDropRef]);
  return (itemKey, to) => drops?.notify({ nodeKey, itemKey, to });
};
