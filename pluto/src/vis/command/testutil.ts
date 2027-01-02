// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import { expect } from "vitest";

// The browser places an open confirm in a few frames.
const MAX_FRAMES = 60;

/**
 * Waits until the browser places the open confirm, which takes no press before that, and
 * fails when it does not open. Each frame has its own act, because an act holds back the
 * render that places it, and a render outside an act fails the spec.
 */
export const untilAsked = async (dialog: () => HTMLElement | null): Promise<void> => {
  const isPlaced = (): boolean =>
    dialog()?.classList.contains("lyra--visible") ?? false;
  for (let i = 0; i < MAX_FRAMES && !isPlaced(); i++)
    await act(async () => await scheduler.nextFrame());
  expect(isPlaced(), `the confirm did not open in ${MAX_FRAMES} frames`).toBe(true);
};
