// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import { beforeAll } from "vitest";

import { loadMath } from "@/input/math";
import { loadLanguage } from "@/input/time/suggest";

/**
 * Loads the time inputs' phrase parser before the tests of the calling suite. Otherwise
 * the load can finish during a test and update every mounted time input outside act.
 * Call it from a setup file or a describe block.
 */
export const preloadTimeLanguage = (): void => beforeAll(loadLanguage);

/**
 * Loads the mathjs instance of the number inputs before the tests of the calling suite.
 * Otherwise the first unit or expression a test commits waits for the load, which can
 * take longer than a wait allows on a busy machine. Call it from a setup file or a
 * describe block.
 */
export const preloadMath = (): void => beforeAll(loadMath);

/**
 * Waits until each number input evaluation that started has committed. Once mathjs
 * loads, an evaluation runs in microtasks, so the next task comes after it.
 */
export const settleMath = async (): Promise<void> =>
  await act(async () => {
    await loadMath();
    await scheduler.nextTask();
  });
