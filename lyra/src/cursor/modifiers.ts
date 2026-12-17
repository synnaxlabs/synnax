// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefObject, useEffect, useRef } from "react";

/** The modifier keys held during an event, named as the event names them. */
export interface Modifiers {
  shiftKey: boolean;
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
}

const NONE: Modifiers = {
  shiftKey: false,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
};

// A wheel event is left out: a trackpad pinch sends wheel events with ctrlKey set.
const EVENTS = ["keydown", "keyup", "pointerdown", "pointermove", "click"] as const;

/**
 * Returns a ref that holds the modifier keys of the last key, pointer, or click event
 * in the window, for a handler that gets no event of its own, such as a list's select
 * callback. Each event sets every key, and a lost window focus clears them, so a key
 * released outside the window never stays held.
 */
export const useModifiersRef = (): RefObject<Modifiers> => {
  const ref = useRef<Modifiers>(NONE);
  useEffect(() => {
    const read = (e: KeyboardEvent | MouseEvent): void => {
      const { shiftKey, altKey, ctrlKey, metaKey } = e;
      ref.current = { shiftKey, altKey, ctrlKey, metaKey };
    };
    const clear = (): void => {
      ref.current = NONE;
    };
    const listeners = new AbortController();
    const { signal } = listeners;
    EVENTS.forEach((type) =>
      window.addEventListener(type, read, { capture: true, signal }),
    );
    window.addEventListener("blur", clear, { signal });
    return () => listeners.abort();
  }, []);
  return ref;
};
