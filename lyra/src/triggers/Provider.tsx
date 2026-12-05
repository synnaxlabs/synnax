// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type destructor, TimeSpan, TimeStamp, xy } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useRef } from "react";

import { context } from "@/context";
import { useStateRef } from "@/hooks";
import {
  type Callback,
  eventKey,
  isTextEntryKey,
  type Key,
  match,
  type MatchOptions,
  MODIFIER_KEYS,
  MOUSE_KEYS,
  type MouseKey,
  type Trigger,
} from "@/triggers/triggers";
import { isInputOrContentEditable } from "@/util";

/** Subscribes to every trigger event, returning the unsubscribe. */
export interface Listen {
  (callback: Callback, priority?: number): destructor.Destructor;
}

/** State the {@link Provider} publishes. */
export interface ContextValue {
  listen: Listen;
  reserved: Trigger[];
}

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: { listen: () => () => {}, reserved: [] },
  displayName: "Triggers.Context",
});
export { useContext };

/** @returns whether the host keeps trigger for itself, so no hint should show it. */
export const useReserved = (trigger: Trigger): boolean =>
  useContext().reserved.some((r) => array.equalUnordered(r, trigger));

interface RefState {
  next: Trigger;
  prev: Trigger;
  last: TimeStamp;
  /** Whether the default of the last press was stopped, so its repeats stop theirs. */
  prevented: boolean;
}

const ZERO_REF_STATE: RefState = {
  next: [],
  prev: [],
  last: new TimeStamp(0),
  prevented: false,
};

// A release with no event of its own, such as one for a lost key up, has no default.
const NOOP = (): void => {};

const EXCLUDE_TRIGGERS = ["CapsLock"];
const NO_TRIGGERS: Trigger[] = [];
const DOUBLE_PRESS_WINDOW = TimeSpan.milliseconds(300).valueOf();

// Native text-editing shortcuts (select-all, copy, paste, cut) the browser owns inside
// any text field. We drop them while a text-entry element is focused so app-level
// handlers can't hijack them. Undo/redo is excluded — Synnax's controlled inputs often
// lack working native undo, so app-level undo is usually what the user wants.
const NATIVE_TEXT_EDIT_KEYS: Key[] = ["A", "C", "V", "X"];

/** Props for {@link Provider}. */
export interface ProviderProps extends PropsWithChildren {
  /** Triggers whose browser default is suppressed, such as the browser's own find. */
  preventDefaultOn?: Trigger[];
  preventDefaultOptions?: MatchOptions;
  /** Triggers the host intercepts before the page sees them, such as a browser's
   * new-tab shortcut. {@link Text} hides their hints. */
  reserved?: Trigger[];
}

const shouldTriggerOnKeyDown = (key: Key, e: KeyboardEvent): boolean => {
  if (EXCLUDE_TRIGGERS.includes(key)) return false;
  if (!isInputOrContentEditable(e)) return true;
  // A bare printable key in a text field is text entry, not a trigger.
  if (isTextEntryKey(key) && !e.ctrlKey && !e.metaKey) return false;
  // Let the browser own native text-editing shortcuts within the field.
  if ((e.ctrlKey || e.metaKey) && NATIVE_TEXT_EDIT_KEYS.includes(key)) return false;
  return true;
};

// macOS sends no key up for a key pressed while Cmd is held, so a fresh press of a held
// key means its key up was lost. Modifier and mouse keys are exempt, as more than one
// input maps to each.
const isLostRelease = (key: Key, e: KeyboardEvent | MouseEvent): boolean =>
  e instanceof KeyboardEvent && !e.repeat && !MODIFIER_KEYS.includes(key);

/**
 * @returns the keys still held as key goes down. A press under Cmd ends the earlier
 * keys that are not modifiers, as macOS sent no key up for them. A modifier that the
 * event flags show is added, as it can go down before the window has the focus.
 */
const heldAt = (keys: Trigger, key: Key, e: KeyboardEvent | MouseEvent): Trigger => {
  const held =
    e.metaKey && !MODIFIER_KEYS.includes(key)
      ? keys.filter(
          (k) => MODIFIER_KEYS.includes(k) || MOUSE_KEYS.includes(k as MouseKey),
        )
      : keys;
  const flagged: Array<[Key, boolean]> = [
    ["Control", e.metaKey || e.ctrlKey],
    ["Alt", e.altKey],
    ["Shift", e.shiftKey],
  ];
  const missed = flagged
    .filter(([k, down]) => down && k !== key && !held.includes(k))
    .map(([k]) => k);
  return [...missed, ...held];
};

/** @returns the state once key lifts. */
const release = (
  state: RefState,
  key: Key,
  e: KeyboardEvent | MouseEvent,
): RefState => {
  let next = state.next.filter((k) => k !== key && !MOUSE_KEYS.includes(k as MouseKey));
  // Safari does not always send the key up for Shift, so the shiftKey flag decides.
  if (!e.shiftKey && next.includes("Shift")) next = next.filter((k) => k !== "Shift");
  // A key that is not a modifier gets no key up while Cmd is held on macOS, so the Cmd
  // release drops it. A stuck key could match a later shortcut, such as a lone Cmd
  // press matching Cmd+P.
  if ("code" in e && e.code.includes("Meta"))
    next = next.filter((k) => MODIFIER_KEYS.includes(k));
  return { ...state, next, prev: state.next, prevented: false };
};

/**
 * Listens for keyboard and mouse input on the window and fans it out to every
 * {@link use} subscriber, highest priority first. Mount one near the root of the
 * app. Keystrokes inside a text field reach subscribers only when they carry a
 * modifier.
 */
export const Provider = ({
  children,
  preventDefaultOn,
  preventDefaultOptions,
  reserved = NO_TRIGGERS,
}: ProviderProps): ReactElement => {
  // We track mouse movement to allow for cursor position on keyboard events;
  const cursor = useRef<xy.XY>(xy.ZERO);
  const handleMouseMove = (e: MouseEvent): void => {
    cursor.current = xy.construct(e);
  };

  // All registered triggers and callbacks, kept sorted by priority descending.
  // Same-priority entries are stored in insertion order. Higher priority subscribers
  // receive events first and can stop propagation to lower priority subscribers.
  const registry = useRef<Array<{ callback: Callback; priority: number }>>([]);

  const [, setCurr] = useStateRef<RefState>({ ...ZERO_REF_STATE });

  const updateListeners = (
    state: RefState,
    target: HTMLElement,
    preventDefault: () => void,
  ): void => {
    const next = state.next.length > 0 ? [state.next] : [];
    const prev = state.prev.length > 0 ? [state.prev] : [];
    let minPriority = -Infinity;
    for (const { callback, priority } of registry.current) {
      if (priority < minPriority) break;
      const stopPropagation = () => {
        minPriority = priority;
      };
      callback({
        target,
        next,
        prev,
        cursor: cursor.current,
        stopPropagation,
        preventDefault,
      });
    }
  };

  const handleKeyDown = (e: KeyboardEvent | MouseEvent): void => {
    const key = eventKey(e);
    if (key == null) return;
    // We prevent the default behavior of arrow keys to prevent scrolling and movement
    // of the cursor. We might want to move this elsewhere in the future.
    if (["ArrowUp", "ArrowDown"].includes(key)) e.preventDefault();
    // We don't want to trigger any events for excluded keys.
    // If our target element is an input, we don't want to trigger any events.
    if (!shouldTriggerOnKeyDown(key, e as KeyboardEvent)) return;
    setCurr((curr) => {
      let prev = curr;
      if (curr.next.includes(key)) {
        if (!isLostRelease(key, e)) {
          if (curr.prevented) e.preventDefault();
          return curr;
        }
        prev = release(curr, key, e);
        updateListeners(prev, e.target as HTMLElement, NOOP);
      }
      const next: Trigger = [...heldAt(prev.next, key, e), key];
      // This is considered a double press.
      if (
        prev.prev.includes(key) &&
        TimeStamp.since(prev.last).valueOf() < DOUBLE_PRESS_WINDOW
      )
        next.push(key);
      const nextState: RefState = {
        next,
        prev: prev.next,
        last: TimeStamp.now(),
        prevented: false,
      };
      const preventDefault = (): void => {
        e.preventDefault();
        nextState.prevented = true;
      };
      if (shouldPreventDefault(next, preventDefaultOn, preventDefaultOptions))
        preventDefault();
      updateListeners(nextState, e.target as HTMLElement, preventDefault);
      return nextState;
    });
  };

  const handleKeyUp = (e: KeyboardEvent | MouseEvent): void => {
    const key = eventKey(e);
    if (key == null) return;
    // We prevent the default behavior of arrow keys to prevent scrolling and movement
    if (["ArrowUp", "ArrowDown"].includes(key)) e.preventDefault();
    // We don't want to trigger any events for excluded keys.
    if (EXCLUDE_TRIGGERS.includes(key)) return;
    setCurr((prevS) => {
      const nextS = release(prevS, key, e);
      const preventDefault = (): void => e.preventDefault();
      if (shouldPreventDefault(nextS.next, preventDefaultOn, preventDefaultOptions))
        preventDefault();
      updateListeners(nextS, e.target as HTMLElement, preventDefault);
      return nextS;
    });
  };

  /**
   * If the mouse leaves the window, we want to clear all triggers. This prevents issues
   * with the user holding down a key and then moving the mouse out of the window.
   */
  const handlePageVisibility = (event: Event): void => {
    setCurr((prevS) => {
      const prev = prevS.next;
      const nextS: RefState = { ...prevS, next: [], prev, prevented: false };
      updateListeners(nextS, event.target as HTMLElement, NOOP);
      return nextS;
    });
  };

  useEffect(() => {
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("keyup", handleKeyUp);
    window.addEventListener("mousemove", handleMouseMove);
    window.addEventListener("mousedown", handleKeyDown);
    window.addEventListener("mouseup", handleKeyUp);
    window.addEventListener("dragend", handleKeyUp);
    window.addEventListener("drop", handleKeyUp);
    window.addEventListener("blur", handlePageVisibility);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("keyup", handleKeyUp);
      window.removeEventListener("mousemove", handleMouseMove);
      window.removeEventListener("mousedown", handleKeyDown);
      window.removeEventListener("mouseup", handleKeyUp);
      window.removeEventListener("dragend", handleKeyUp);
      window.removeEventListener("drop", handleKeyUp);
      window.removeEventListener("blur", handlePageVisibility);
    };
  }, [handleKeyDown, handleKeyUp, handleMouseMove, handlePageVisibility]);

  const listen: Listen = (callback, priority = 0) => {
    const entries = registry.current;
    let i = 0;
    while (i < entries.length && entries[i].priority >= priority) i++;
    entries.splice(i, 0, { callback, priority });
    return () => {
      const idx = entries.findIndex((e) => e.callback === callback);
      if (idx >= 0) entries.splice(idx, 1);
    };
  };

  const ctxValue = { listen, reserved };

  return <Context value={ctxValue}>{children}</Context>;
};

const shouldPreventDefault = (
  t: Trigger,
  preventDefaultOn?: Trigger[],
  preventDefaultOptions?: MatchOptions,
): boolean =>
  preventDefaultOn != null && match([t], preventDefaultOn, preventDefaultOptions);
