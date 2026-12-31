// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useEffect, useState } from "react";

// The nodes and the edges take their places within this many frames.
const OPENING_FRAMES = 10;

/**
 * @param drawn - Whether the diagram draws its nodes and edges. A hidden diagram does
 * not, so it opens again each time it shows.
 * @returns whether the diagram has opened: its first frames are drawn.
 */
export const useOpened = (drawn: boolean): boolean => {
  const [opened, setOpened] = useState(false);
  useEffect(() => {
    if (!drawn) return;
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
  }, [drawn]);
  return opened;
};
