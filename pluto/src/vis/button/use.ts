// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useRef } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import type { Control } from "@/telem/control";
import { button } from "@/vis/button/aether";

export type Mode = button.Mode;

export interface UseProps extends z.input<typeof button.buttonStateZ> {
  aetherKey: string;
  /** guard stops a command that cannot go out, as when another has control. */
  guard?: Control.Parts.Guard;
  /** onPress runs when a press goes out. */
  onPress?: () => void;
  /** onRelease runs when the release of a press goes out. */
  onRelease?: () => void;
}

export interface UseReturn {
  onClick: () => void;
  onMouseDown: () => void;
  /** onMouseUp releases a press that went out, also when control changed since. */
  onMouseUp: () => void;
}

const SEND: Control.Parts.Guard =
  (send) =>
  (...args) => {
    send(...args);
    return true;
  };

export const use = ({
  aetherKey,
  sink,
  mode,
  guard = SEND,
  onPress,
  onRelease,
}: UseProps): UseReturn => {
  const {
    methods: { onMouseDown: press, onMouseUp: release },
  } = Aether.useUnidirectional({
    aetherKey,
    type: button.Button.TYPE,
    schema: button.buttonStateZ,
    methods: button.buttonMethodsZ,
    state: { sink, mode },
  });
  const pressed = useRef(false);
  // No handler passes the event of React on to a method of the worker.
  const send = guard(() => release());
  const sendPress = guard(() => press());
  return {
    onClick: () => {
      if (send()) onPress?.();
    },
    onMouseDown: () => {
      pressed.current = sendPress();
      if (pressed.current) onPress?.();
    },
    onMouseUp: () => {
      if (pressed.current) {
        release();
        onRelease?.();
      }
      pressed.current = false;
    },
  };
};
