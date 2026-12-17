// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript, INTEGRATIONS, sendSetpoint, serialDevice } from "./common/bus";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/serial/write-task` (Create a serial write task): send lines
 * such as `SET,37.25` to a simulated controller. The shot adds a target with a new text
 * message, sets a delimited framing in the ICD editor, sets the prefix `SET`, adds a
 * setpoint field at position 1 that sends the commands of a channel, and starts the
 * task.
 */
export default busTaskScript(serialDevice("Controller"), {
  item: "Create write task",
  channels: sendSetpoint({ task: "Serial write task", framing: true }),
});
