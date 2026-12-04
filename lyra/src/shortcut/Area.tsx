// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { destructor } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  useEffect,
  useRef,
  useState,
} from "react";

import { context } from "@/context";
import { useSyncedRef } from "@/hooks";

/** A part of the page that provides commands. Areas nest. */
export interface Node {
  parent: Node | null;
  depth: number;
  active: RefObject<boolean>;
  /** The element the area needs the focus in, or null when it needs none. */
  focus: RefObject<Element | null> | null;
  /** Rises with each mount, so the area mounted last holds the highest. */
  mounted: RefObject<number>;
}

/** Registers a handler for a command in an area, returning the unregister. */
export type Provide = (
  command: string,
  node: Node,
  handler: RefObject<() => void>,
) => destructor.Destructor;

export interface AreaContextValue {
  node: Node;
  provide: Provide;
  /** @returns a number higher than any it returned before. */
  next: () => number;
}

const [AreaContext, useAreaContext] = context.create<AreaContextValue>({
  displayName: "Shortcut.Area",
  providerName: "Shortcut.Provider",
});
export { AreaContext };

const holdsFocus = ({ focus }: Node): boolean =>
  focus?.current?.contains(document.activeElement) === true;

/** @returns whether the node and every area around it are active. */
export const isActive = (node: Node | null): boolean =>
  node == null ||
  (node.active.current &&
    (node.focus == null || holdsFocus(node)) &&
    isActive(node.parent));

/** @returns whether the node or an area around it holds the focus. */
export const isFocused = (node: Node | null): boolean =>
  node != null && (holdsFocus(node) || isFocused(node.parent));

/** Props for {@link Area}. */
export interface AreaProps extends PropsWithChildren {
  active: boolean;
  /**
   * The element the area needs the focus in, such as a tree. The area provides its
   * commands only while the focus is inside the element.
   */
  focus?: RefObject<Element | null>;
}

/**
 * Provides the commands of its subtree while active is true and every area around it
 * is active. A key runs the command of an area that holds the focus first, then of the
 * deepest active area that provides one for it. At equal depth, the area mounted last
 * wins.
 */
export const Area = ({ active, focus, children }: AreaProps): ReactElement => {
  const parent = useAreaContext("Shortcut.Area");
  const activeRef = useSyncedRef(active);
  const mounted = useRef(0);
  const [value] = useState<AreaContextValue>(() => ({
    node: {
      parent: parent.node,
      depth: parent.node.depth + 1,
      active: activeRef,
      focus: focus ?? null,
      mounted,
    },
    provide: parent.provide,
    next: parent.next,
  }));
  useEffect(() => {
    mounted.current = parent.next();
  }, [parent]);
  return <AreaContext value={value}>{children}</AreaContext>;
};

/**
 * Runs handler when a key bound to the command is pressed, or when the command runs
 * from {@link useContext}, while the enclosing area is the one that wins it.
 */
export const useCommand = (command: string, handler: () => void): void => {
  const { node, provide } = useAreaContext("Shortcut.useCommand");
  const handlerRef = useSyncedRef(handler);
  useEffect(() => provide(command, node, handlerRef), [command, node, provide]);
};
