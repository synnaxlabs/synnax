// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTimed } from "@/scheduler/timer";
import type { CrudeTimeSpan } from "@/telem";

// DebouncedFn is the function returned by debounce. It carries cancel and flush handles
// so callers (e.g., React cleanup paths) can drop pending invocations or force them to
// run immediately on demand. Shape matches lodash.debounce.
export interface DebouncedFn<Args extends unknown[]> {
  (...args: Args): void;
  cancel: () => void;
  flush: () => void;
}

export const debounce = <Args extends unknown[]>(
  func: (...args: Args) => void,
  waitFor: CrudeTimeSpan,
): DebouncedFn<Args> => createTimed(func, waitFor, (period) => period.milliseconds);
