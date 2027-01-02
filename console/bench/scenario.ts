// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import type { Page } from "playwright";

/** One thing a user does in the scenario, such as opening a form. */
export interface Action {
  name: string;
  /** The steps in one act, such as key presses. Costs are given for each step. */
  steps: number;
  /** Whether to report the frame rate, for an action that must look smooth. */
  smooth?: boolean;
  /** Puts the page in the state that the act starts from. Not measured. */
  reset: () => Promise<void>;
  act: () => Promise<void>;
}

/** A screen of the Console and the actions to measure on it. */
export interface Scenario {
  /** Creates the data that the screen shows and returns the name of its project. */
  create: (client: Synnax) => Promise<string>;
  /** Waits until the opened project shows the screen, and returns its actions. */
  open: (page: Page) => Promise<Action[]>;
}
