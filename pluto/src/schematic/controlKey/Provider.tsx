// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { destructor } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  use,
  useEffect,
  useState,
} from "react";

import type { Target } from "@/schematic/controlKey/press";

/** Targets are the controls of one node that control keys press. */
export interface Targets {
  /** whole is the control of the whole node. */
  whole?: Target;
  /** parts are the controls of the part interactions, by interaction key. */
  parts?: Record<string, Target>;
}

interface Registry {
  set: (node: string, targets: RefObject<Targets>) => destructor.Destructor;
  get: (node: string, interaction?: string) => Target | undefined;
}

const createRegistry = (): Registry => {
  const nodes = new Map<string, RefObject<Targets>>();
  return {
    set: (node, targets) => {
      nodes.set(node, targets);
      return () => {
        if (nodes.get(node) === targets) nodes.delete(node);
      };
    },
    get: (node, interaction) => {
      const targets = nodes.get(node)?.current;
      return interaction == null ? targets?.whole : targets?.parts?.[interaction];
    },
  };
};

const Context = createContext<Registry | null>(null);
Context.displayName = "Schematic.ControlKey.Context";

/**
 * Provider holds the targets that the nodes of a schematic register. Mount it above the
 * nodes and the {@link Listener}.
 */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const [registry] = useState(createRegistry);
  return <Context value={registry}>{children}</Context>;
};

// useRegistry returns the registry of the nearest Provider, or null outside one.
export const useRegistry = (): Registry | null => use(Context);

/**
 * Registers the controls of the node with key node, so its control keys press them.
 * A press reads the newest targets, and a change of targets renders nothing again.
 * Outside a Provider, it does nothing.
 */
export const useTargets = (node: string, targets: Targets): void => {
  const registry = use(Context);
  const ref = useSyncedRef(targets);
  useEffect(() => registry?.set(node, ref), [registry, node, ref]);
};
