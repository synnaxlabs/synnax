// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { state, TimeSpan } from "@synnaxlabs/x";
import { type PointerEventHandler, useEffect, useRef, useState } from "react";

import type { FrameProps } from "@/dialog/Frame";

// How long the dialog stays open after the pointer leaves, so the pointer can cross the
// gap from the trigger to the dialog.
const CLOSE_DELAY = TimeSpan.milliseconds(150);

type Mode = "hover" | "pinned" | null;

/** Return of {@link useHoverOpen}. */
export interface UseHoverOpenReturn {
  /** Closes the dialog, also one that a click holds open. */
  close: () => void;
  /** Pass to the {@link Frame}. */
  frame: Required<Pick<FrameProps, "visible" | "onVisibleChange">>;
  /** Pass to the button that opens the dialog. */
  trigger: {
    onPointerEnter: PointerEventHandler;
    onPointerLeave: PointerEventHandler;
    onClick: () => void;
  };
  /** Pass to the {@link Dialog}. */
  dialog: {
    onPointerEnter: PointerEventHandler;
    onPointerLeave: PointerEventHandler;
  };
}

/**
 * Opens a dialog while the pointer is on its trigger or on the dialog. A click on the
 * trigger holds the dialog open until a click outside or Escape closes it.
 */
export const useHoverOpen = (): UseHoverOpenReturn => {
  const [mode, setMode] = useState<Mode>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(closeTimer.current), []);
  const cancelClose = (): void => clearTimeout(closeTimer.current);
  const scheduleClose = (): void => {
    cancelClose();
    closeTimer.current = setTimeout(
      () => setMode((m) => (m === "hover" ? null : m)),
      CLOSE_DELAY.milliseconds,
    );
  };
  return {
    close: () => setMode(null),
    frame: {
      visible: mode != null,
      onVisibleChange: (arg) =>
        setMode((m) => (state.resolve(arg, m != null) ? "pinned" : null)),
    },
    trigger: {
      onPointerEnter: () => {
        cancelClose();
        setMode((m) => m ?? "hover");
      },
      onPointerLeave: scheduleClose,
      onClick: () => setMode("pinned"),
    },
    dialog: { onPointerEnter: cancelClose, onPointerLeave: scheduleClose },
  };
};
