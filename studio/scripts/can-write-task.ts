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
import { selectMessage } from "./common/icd";
import { choose, setText } from "./common/task";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/can/write-task` (Create a CAN write task): send the torque
 * request of the docs on `vcan0` every 10 ms. The shot adds a target, gives its new
 * binary message the CAN ID 0x200, adds a torque field of 16 signed bits at 0.1 Nm/bit
 * that sends the commands of a channel, sets the period, and starts the task. Records
 * on Linux only: see `INTEGRATIONS`.
 */
export default busTaskScript(canBus("Engine"), {
  item: "Create write task",
  channels: async (session, form) => {
    await canMessage({
      add: "Add target",
      id: "0x200",
      field: "torque",
      set: async (s, pane) => {
        await setText(s, pane, "Bit length", "16");
        await choose(s, pane, "Type", "Signed integer");
        await setText(s, pane, "Scale", "0.1");
      },
    })(session, form);
    await selectMessage(session, form);
    await setText(session, form, "Period", "10");
  },
});
