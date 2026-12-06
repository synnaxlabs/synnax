// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";

/** Target is what a control key does to one control of a node. */
export interface Target {
  /** down runs when the key goes down. */
  down?: () => void;
  /** up runs when the key comes up, and when the press ends early. */
  up?: () => void;
  /** click runs at the key up, or once the key has stayed down for delay. */
  click?: () => void;
  /** delay is how long the key stays down before click runs. Zero runs it at the up. */
  delay?: CrudeTimeSpan;
}

export interface Gates {
  /** armed reports whether a write that acts may fire now. */
  armed: () => boolean;
  /** acquired reports whether the schematic holds control now. */
  acquired: () => boolean;
}

/** Press is one control key that is down. */
export interface Press {
  /** release ends the press at its key up. */
  release: () => void;
  /** cancel ends the press with no click, and runs up when rest is true. */
  cancel: (rest: boolean) => void;
}

/**
 * Starts a press of target. Call it only while armed. A write that acts reads gates
 * again when it fires, so a click never fires after control or the area changed.
 */
export const press = (target: Target, { armed, acquired }: Gates): Press => {
  target.down?.();
  const delay = new TimeSpan(target.delay ?? 0);
  let timer: ReturnType<typeof setTimeout> | undefined;
  if (target.click != null && !delay.isZero)
    timer = setTimeout(() => {
      timer = undefined;
      if (armed()) target.click?.();
    }, delay.milliseconds);
  const stop = (): void => {
    if (timer != null) clearTimeout(timer);
    timer = undefined;
  };
  return {
    release: () => {
      stop();
      if (acquired()) target.up?.();
      if (delay.isZero && armed()) target.click?.();
    },
    cancel: (rest) => {
      stop();
      if (rest) target.up?.();
    },
  };
};
