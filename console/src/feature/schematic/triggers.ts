// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Triggers } from "@synnaxlabs/lyra/triggers";

/**
 * The keys that copy and paste properties. The canvas binds them, and the menu shows
 * them.
 */
export const PROPERTIES_TRIGGERS = {
  copy: ["Control", "Alt", "C"],
  paste: ["Control", "Alt", "V"],
} satisfies Record<string, Triggers.Trigger>;
