// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { useEffect, useRef } from "react";

import { type Press, press } from "@/schematic/controlKey/press";
import { useRegistry } from "@/schematic/controlKey/Provider";

export interface ListenerProps {
  /** schematic is the key of the schematic. */
  schematic: schematic.Key;
  /** name is the name of the schematic. */
  name: string;
  /** keys are the control keys of the schematic. */
  keys: schematic.ControlKey[];
  /** acquired is true while the schematic holds control. */
  acquired: boolean;
}

const FUNCTION_KEY = /^F([1-9]|1[0-2])$/;

const functionOf = (key: string): number | null => {
  const match = FUNCTION_KEY.exec(key);
  return match == null ? null : Number(match[1]);
};

const keyName = ({ function: fn, shifted }: schematic.ControlKey): string =>
  Shortcut.format([
    { key: `F${fn}`, shift: shifted, mod: false, control: false, alt: false },
  ]);

/**
 * Listener presses the control of each control key of a schematic while the schematic
 * holds control and its area takes keys. A key pressed without control adds a status
 * and writes nothing. The end of control, a window blur, and an unmount end each press
 * with no click. Render it inside a {@link Provider} while the schematic is not
 * editable.
 */
export const Listener = ({
  schematic: key,
  name,
  keys,
  acquired,
}: ListenerProps): null => {
  const registry = useRegistry();
  const keysActive = Shortcut.useKeysActive();
  const addStatus = Status.useAdder();
  const held = useRef(new Map<string, Press>());
  const state = useSyncedRef({ key, name, keys, acquired, keysActive, addStatus });

  useEffect(() => {
    const presses = held.current;
    const gates = {
      acquired: () => state.current.acquired,
      armed: () => state.current.acquired && state.current.keysActive(),
    };
    const handleKeyDown = (e: KeyboardEvent): void => {
      const { keys, acquired, keysActive, addStatus } = state.current;
      if (e.repeat || e.defaultPrevented || isInputOrContentEditable(e)) return;
      if (e.ctrlKey || e.metaKey || e.altKey || !keysActive()) return;
      const fn = functionOf(e.key);
      const k = keys.find((c) => c.function === fn && c.shifted === e.shiftKey);
      if (k == null) return;
      // A browser reloads on F5 and finds on F3.
      e.preventDefault();
      if (!acquired) {
        const { name } = state.current;
        addStatus({
          key: `control-key-${state.current.key}`,
          variant: "warning",
          name,
          message: "Control key not active",
          description: `Take control of ${name} to use ${keyName(k)}.`,
        });
        return;
      }
      const target = registry?.get(k.node, k.interaction);
      if (target == null || presses.has(e.code)) return;
      presses.set(e.code, press(target, gates));
    };
    const handleKeyUp = (e: KeyboardEvent): void => {
      const p = presses.get(e.code);
      if (p == null) return;
      presses.delete(e.code);
      p.release();
    };
    const handleBlur = (): void => {
      for (const p of presses.values()) p.cancel(state.current.acquired);
      presses.clear();
    };
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("keyup", handleKeyUp);
    window.addEventListener("blur", handleBlur);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("keyup", handleKeyUp);
      window.removeEventListener("blur", handleBlur);
      for (const p of presses.values()) p.cancel(true);
      presses.clear();
    };
  }, [registry, state]);

  // The controller writes the rest value of each held momentary press before it gives
  // up control, so this up writes nothing.
  useEffect(() => {
    if (acquired) return;
    for (const p of held.current.values()) p.cancel(true);
    held.current.clear();
  }, [acquired]);
  return null;
};
