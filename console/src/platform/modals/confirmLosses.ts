// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";

/**
 * Asks before a change removes content, and asks again when what it removes changes
 * while the question is open, as when another person edits the same document.
 * @param read - Returns what the change removes now.
 * @param ask - Asks about the losses. Resolves true when the person confirms.
 * @param isSame - Whether two reads show a person the same losses.
 * @returns true when the change may go ahead.
 */
export const confirmLosses = async <Loss>(
  read: () => Loss[],
  ask: (losses: Loss[]) => Promise<boolean | null>,
  isSame: (a: Loss[], b: Loss[]) => boolean = deep.equal,
): Promise<boolean> => {
  let losses = read();
  while (losses.length > 0) {
    if ((await ask(losses)) !== true) return false;
    const now = read();
    if (isSame(losses, now)) return true;
    losses = now;
  }
  return true;
};
