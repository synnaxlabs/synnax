// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript } from "./common/bus";
import { canBus, canMessage, INTEGRATIONS } from "./common/can";
import { selectField } from "./common/icd";
import { choose, setText } from "./common/task";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/can/read-task` (Create a CAN read task): read the EEC1
 * frames that a simulated engine sends on `vcan0`. The shot adds an entry, gives its
 * new binary message the extended CAN ID 0x0CF00400, adds a speed field of 16 unsigned
 * bits from bit 24 at 0.125 rpm/bit, and starts the task. Records on Linux only: see
 * `INTEGRATIONS`.
 */
export default busTaskScript(canBus("Engine", { engine: true }), {
  item: "Create read task",
  channels: async (session, form) => {
    await canMessage({
      add: "Add entry",
      id: "0x0CF00400",
      extended: true,
      field: "speed",
      set: async (s, pane) => {
        await setText(s, pane, "Start bit", "24");
        await setText(s, pane, "Bit length", "16");
        await choose(s, pane, "Type", "Unsigned integer");
        await setText(s, pane, "Scale", "0.125");
      },
    })(session, form);
    await selectField(session, form, "speed");
  },
});
