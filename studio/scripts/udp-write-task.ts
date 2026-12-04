// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript, INTEGRATIONS, sendSetpoint, udpDevice } from "./common/bus";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/udp/write-task` (Create a UDP write task): send datagrams
 * such as `SET,37.25` to a simulated controller. The shot adds a target with a new text
 * message, sets the prefix `SET`, adds a setpoint field at position 1 that sends the
 * commands of a channel, and starts the task. Each datagram holds one message, so the
 * ICD needs no framing.
 */
export default busTaskScript(udpDevice("Controller"), {
  item: "Create write task",
  channels: sendSetpoint({ task: "UDP write task", framing: false }),
});
