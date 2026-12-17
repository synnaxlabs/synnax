// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { beforeAll } from "vitest";

import { loadLanguage } from "@/input/time/suggest";

/**
 * Loads the time inputs' phrase parser before the tests of the calling suite. Otherwise
 * the load can finish during a test and update every mounted time input outside act.
 * Call it from a setup file or a describe block.
 */
export const preloadTimeLanguage = (): void => beforeAll(loadLanguage);

/**
 * Loads mathjs before the tests of the calling suite. A numeric input loads it on the
 * first expression or unit it commits, and a cold load can outlast a wait for the
 * committed value. Call it from a setup file or a describe block.
 */
export const preloadMath = (): void =>
  beforeAll(async () => {
    await import("mathjs");
  });
