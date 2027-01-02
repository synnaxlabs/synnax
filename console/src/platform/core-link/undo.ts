// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, sync } from "@synnaxlabs/x";

import { ANSWER_LIMIT } from "@/platform/core-link/limit";

/** A failed step takes back the steps before it, the last one first. */
export class Undo {
  private readonly steps: { made: string; remove: () => Promise<unknown> }[] = [];

  add(made: string, remove: () => Promise<unknown>): void {
    this.steps.push({ made, remove });
  }

  /**
   * @returns what stays, because it could not be removed or its Core does not answer.
   */
  async apply(): Promise<string[]> {
    const left = this.steps.toReversed();
    const removeAll = async (): Promise<void> => {
      for (const step of [...left])
        try {
          await step.remove();
          left.splice(left.indexOf(step), 1);
        } catch (e) {
          console.error(`failed to remove ${step.made}`, e);
        }
    };
    try {
      await sync.withTimeout(
        removeAll(),
        ANSWER_LIMIT,
        () => new Error(`no answer within ${ANSWER_LIMIT.toString()}`),
      );
    } catch (e) {
      console.error("failed to remove all that a link made", e);
    }
    return left.map(({ made }) => made);
  }
}

const describeLeft = (left: string[]): string =>
  `Delete what is left: ${left.join(", ")}.`;

/**
 * Makes all of something, or takes back what it made.
 * @throws the error of the step that failed, with what stays, if anything.
 */
export const allOrNothing = async <T>(
  make: (undo: Undo) => Promise<T>,
  describe = describeLeft,
): Promise<T> => {
  const undo = new Undo();
  try {
    return await make(undo);
  } catch (e) {
    const left = await undo.apply();
    if (left.length === 0) throw errors.fromUnknown(e);
    const reason = errors.fromUnknown(e).message;
    throw new Error(`${reason} ${describe(left)}`, { cause: e });
  }
};
