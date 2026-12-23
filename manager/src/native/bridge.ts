// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Core } from "@/core";

/** What the pages of the tool ask of its native side. */
export interface Bridge {
  /**
   * Calls onChange with the state of the Core now, and again at each change.
   * @returns a function that ends the calls.
   */
  watch: (onChange: (snapshot: Core.Snapshot) => void) => () => void;
  /** Opens the window, or brings it to the front. */
  openWindow: () => Promise<void>;
  closePanel: () => Promise<void>;
  /** Gives the panel the height of its page, in CSS pixels. */
  resizePanel: (height: number) => Promise<void>;
}
