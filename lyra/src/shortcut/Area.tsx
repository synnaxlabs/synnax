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

/** A boolean, or a getter read at the moment a key runs. */
export type Condition = boolean | (() => boolean);

/** A part of the page that provides commands. Areas nest. */
export interface Node {
  parent: Node | null;
  depth: number;
  active: RefObject<Condition>;
  /** Whether a key runs the commands of the area. */
  keysActive: RefObject<Condition>;
  /** Whether the area shows over the page, as a dialog or a menu does. */
  overlay: boolean;
  /** The element the area needs the focus in, or null when it needs none. */
  focus: RefObject<Element | null> | null;
  /** Rises with each mount, so the area mounted last holds the highest. */
  mounted: RefObject<number>;
  /** The name of the area, such as the type of a tab. */
  name: RefObject<string | undefined>;
}

/**
 * Registers a handler for a command in an area, the handler a key runs, and whether a
 * held key runs it again, returning the unregister.
 */
export type Provide = (
  command: string,
  node: Node,
  handler: RefObject<() => void>,
  onKey: RefObject<() => void>,
  repeat: RefObject<boolean>,
) => destructor.Destructor;

export interface AreaContextValue {
  node: Node;
  provide: Provide;
  /** Registers an overlay while it shows, returning the unregister. */
  show: (overlay: Node) => destructor.Destructor;
  /** @returns a number higher than any it returned before. */
  next: () => number;
}

// Outside a provider, no area is active and a provided command goes nowhere.
const INERT: AreaContextValue = {
  node: {
    parent: null,
    depth: 0,
    active: { current: false },
    keysActive: { current: false },
    overlay: false,
    focus: null,
    mounted: { current: 0 },
    name: { current: undefined },
  },
  provide: () => () => {},
  show: () => () => {},
  next: () => 0,
};

const [AreaContext, useAreaContext] = context.create<AreaContextValue>({
  defaultValue: INERT,
  displayName: "Shortcut.Area",
});
export { AreaContext };

const holds = ({ current }: RefObject<Condition>): boolean =>
  typeof current === "function" ? current() : current;

const holdsFocus = ({ focus }: Node): boolean =>
  focus?.current?.contains(document.activeElement) === true;

// An overlay takes the focus when it opens, so the areas around it need none.
const activeFrom = (node: Node | null, keys: boolean, inOverlay: boolean): boolean => {
  if (node == null) return true;
  if (!holds(node.active) || (keys && !holds(node.keysActive))) return false;
  if (!inOverlay && node.focus != null && !holdsFocus(node)) return false;
  return activeFrom(node.parent, keys, inOverlay || node.overlay);
};

/**
 * @param keys - Also requires that keys run the commands of each area.
 * @returns whether the node and every area around it are active.
 */
export const isActive = (node: Node | null, keys = false): boolean =>
  activeFrom(node, keys, false);

/** @returns whether the node or an area around it holds the focus. */
export const isFocused = (node: Node | null): boolean =>
  node != null && (holdsFocus(node) || isFocused(node.parent));

/** Props for {@link Area}. */
export interface AreaProps extends PropsWithChildren {
  /** A getter suits state that changes with no render, such as where the focus is. */
  active: Condition;
  /**
   * Whether a key runs the commands of the area. While it is false, `run` and
   * `available` of {@link useContext} still find them, and a key goes to the next area
   * that provides its command. A getter suits a key that acts only while a part of the
   * area has the focus. Defaults to true.
   */
  keysActive?: Condition;
  /**
   * Whether the area shows over the page, as a dialog or a menu does. The overlay
   * opened last shows on top, so it wins a key whatever its depth. A key with no
   * modifier but Shift, such as "R", runs only the commands inside it. Defaults to
   * false.
   */
  overlay?: boolean;
  /**
   * The element the area needs the focus in, such as a tree. The area provides its
   * commands only while the focus is inside the element, or while an overlay opened
   * inside the area shows.
   */
  focus?: RefObject<Element | null>;
  /**
   * The name of the area, such as "Schematic". A list of keys, such as a shortcut
   * sheet, groups the commands of the area under it.
   */
  name?: string;
}

/**
 * Provides the commands of its subtree while active is true and every area around it is
 * active. A key runs the command of the active area that ranks highest among those that
 * provide one for it. An overlay wins over the page and over each overlay opened before
 * it. Under the same overlay, an area that holds the focus wins, then the deeper area,
 * then the area mounted last.
 */
export const Area = ({
  active,
  keysActive = true,
  overlay = false,
  focus,
  name,
  children,
}: AreaProps): ReactElement => {
  const parent = useAreaContext();
  const activeRef = useSyncedRef(active);
  const keysActiveRef = useSyncedRef(keysActive);
  const nameRef = useSyncedRef(name);
  const mounted = useRef(0);
  const [value] = useState<AreaContextValue>(() => ({
    node: {
      parent: parent.node,
      depth: parent.node.depth + 1,
      active: activeRef,
      keysActive: keysActiveRef,
      overlay,
      focus: focus ?? null,
      mounted,
      name: nameRef,
    },
    provide: parent.provide,
    show: parent.show,
    next: parent.next,
  }));
  useEffect(() => {
    mounted.current = parent.next();
    return overlay ? parent.show(value.node) : undefined;
  }, [parent]);
  return <AreaContext value={value}>{children}</AreaContext>;
};

/**
 * @returns a getter for whether keys reach the caller: the enclosing area and every
 * area around it are active and take keys. Outside a provider, no area holds them back.
 * It suits a part that reads keys itself, such as a list cursor that listens on the
 * window.
 */
export const useKeysActive = (): (() => boolean) => {
  const { node } = useAreaContext();
  return () => node === INERT.node || isActive(node, true);
};

/** Options for {@link useCommand}. */
export interface UseCommandOptions {
  /**
   * Runs in place of the handler for a key, such as a key that acts only while a person
   * holds it. Defaults to the handler.
   */
  onKey?: () => void;
  /**
   * Runs onKey again on each repeat of a held key, as a held arrow key scrolls. It
   * suits a command that steps, such as a zoom. Defaults to false, so a held key runs
   * the command once.
   */
  repeat?: boolean;
}

/**
 * Runs handler when a key bound to the command is pressed, or when the command runs
 * from {@link useContext}, while the enclosing area is the one that wins it.
 */
export const useCommand = (
  command: string,
  handler: () => void,
  { onKey = handler, repeat = false }: UseCommandOptions = {},
): void => {
  const { node, provide } = useAreaContext();
  const handlerRef = useSyncedRef(handler);
  const onKeyRef = useSyncedRef(onKey);
  const repeatRef = useSyncedRef(repeat);
  useEffect(
    () => provide(command, node, handlerRef, onKeyRef, repeatRef),
    [command, node, provide],
  );
};
