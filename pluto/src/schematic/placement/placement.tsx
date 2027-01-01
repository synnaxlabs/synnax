// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { destructor } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useState,
} from "react";

/** Land adds a node in the view of a schematic's canvas, and selects it. */
export type Land = (
  node: Pick<schematic.Node, "key" | "name" | "config" | "parent">,
) => void;

/** Registry holds the land function of each schematic that shows on a canvas. */
export interface Registry {
  /** @returns a function that removes the land function again. */
  set: (key: schematic.Key, land: Land) => destructor.Destructor;
  /** @returns the schematic's land function, or undefined when no canvas shows it. */
  get: (key: schematic.Key) => Land | undefined;
}

const createRegistry = (): Registry => {
  const lands = new Map<schematic.Key, Land>();
  return {
    set: (key, land) => {
      lands.set(key, land);
      return () => {
        if (lands.get(key) === land) lands.delete(key);
      };
    },
    get: (key) => lands.get(key),
  };
};

const Context = createContext<Registry | null>(null);
Context.displayName = "Schematic.Placement.Context";

/**
 * Provider lets the canvas of a schematic land the nodes that another view adds with no
 * position, such as a click in a symbol list. Mount it above both.
 */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const [registry] = useState(createRegistry);
  return <Context value={registry}>{children}</Context>;
};

/** @returns the registry of the nearest Provider, or null outside one. */
export const useRegistry = (): Registry | null => use(Context);
