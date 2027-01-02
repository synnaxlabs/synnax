// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";

import { createDrift, ENGINE, type Engine } from "@/session/runtime/runtime";

/**
 * Asks the main window to close this window and drop its state, as a normal close does.
 * It needs no store in this window, so a crash screen can call it. In the browser, it
 * does nothing.
 */
export const requestClose = async (engine: Engine = ENGINE): Promise<void> => {
  const drift = createDrift<Drift.StoreState>({}, engine);
  await drift.emit({ action: Drift.closeWindow({ key: drift.label() }) });
};
