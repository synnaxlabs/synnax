// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Dispatch, type SetStateAction, useState } from "react";

import { errorMessage } from "@/ui/clerk";

export interface Action<A extends unknown[] = []> {
  run: (...args: A) => void;
  loading: boolean;
  error: string | null;
}

/** FailureState holds the last error of one action, or of several that share it. */
export type FailureState = [
  error: string | null,
  set: Dispatch<SetStateAction<string | null>>,
];

/**
 * useFailure returns a place for the last error of actions that show it in one spot, so
 * a new run clears the error of any of them.
 */
export const useFailure = (): FailureState => useState<string | null>(null);

/**
 * useAction runs an async handler, tracking its loading state and last error. Pass a
 * `failure` to share the error with other actions.
 */
export const useAction = <A extends unknown[] = []>(
  handler: (...args: A) => Promise<void>,
  failure?: FailureState,
): Action<A> => {
  const [loading, setLoading] = useState(false);
  const own = useFailure();
  const [error, setError] = failure ?? own;
  const run = (...args: A): void => {
    setLoading(true);
    setError(null);
    handler(...args)
      .catch((err: unknown) => setError(errorMessage(err)))
      .finally(() => setLoading(false));
  };
  return { run, loading, error };
};
