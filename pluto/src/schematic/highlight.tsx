// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Store } from "@synnaxlabs/lyra/store";
import type { record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

const Highlight = Store.createMembership("Schematic.Highlight");

/** HighlightProvider holds the keys of the symbols and lines that a schematic
 * outlines. */
export const HighlightProvider = ({ children }: PropsWithChildren): ReactElement => {
  const [keys, setKeys] = useState<record.Key[]>([]);
  return (
    <Highlight.Context value={keys} setValue={setKeys}>
      {children}
    </Highlight.Context>
  );
};

/** useHighlighted returns whether the schematic outlines the symbol or line. */
export const useHighlighted = (key: string): boolean => Highlight.useIsMember(key);

/**
 * @returns a function that outlines the symbols and lines of the keys on the schematic,
 * in place of the ones it outlined before. An empty list clears the outline, and so
 * does an unmount of the caller while its outline shows. Call it from a child of the
 * schematic.
 */
export const useHighlight = (): ((keys: readonly string[]) => void) => {
  const { setValue } = Highlight.useContext();
  const setValueRef = useSyncedRef(setValue);
  // An element that goes away under the pointer gets no mouse leave.
  const shownRef = useRef(false);
  useEffect(
    () => () => {
      if (shownRef.current) setValueRef.current([]);
    },
    [setValueRef],
  );
  return (keys) => {
    shownRef.current = keys.length > 0;
    setValue([...keys]);
  };
};
