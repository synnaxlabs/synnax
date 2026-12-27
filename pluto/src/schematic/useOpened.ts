// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useEffect, useState } from "react";

// The symbols and the lines take their places within this many frames.
const OPENING_FRAMES = 10;

/**
 * @param visible - Whether the schematic is on screen. A hidden one draws nothing, so
 * it opens again each time it shows.
 * @returns whether the schematic has opened: its first frames are drawn.
 */
export const useOpened = (visible: boolean): boolean => {
  const [opened, setOpened] = useState(false);
  useEffect(() => {
    if (!visible) return;
    let left = OPENING_FRAMES;
    let frame = 0;
    const next = (): void => {
      left -= 1;
      if (left === 0) setOpened(true);
      else frame = requestAnimationFrame(next);
    };
    frame = requestAnimationFrame(next);
    return () => {
      cancelAnimationFrame(frame);
      setOpened(false);
    };
  }, [visible]);
  return opened;
};
