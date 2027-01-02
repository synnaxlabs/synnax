// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act } from "@testing-library/react";

/**
 * Waits until the browser places the open confirm, which takes no press before that.
 * Each frame has its own act, because an act holds back the render that places it.
 */
export const untilAsked = async (dialog: () => HTMLElement | null): Promise<void> => {
  while (dialog()?.classList.contains("lyra--visible") !== true)
    await act(async () => await new Promise<number>((r) => requestAnimationFrame(r)));
};
