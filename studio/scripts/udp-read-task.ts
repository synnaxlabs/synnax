// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript, INTEGRATIONS, udpDevice } from "./common/bus";
import { add, addField, floatBits, selectField, selectMessage } from "./common/icd";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/udp/read-task` (Create a UDP read task): read the datagrams
 * that a simulated flow controller sends, each a little-endian float32 flow and float32
 * pressure. The shot adds an entry, which reads a new binary message, adds a flow field
 * and a pressure field as 32-bit floats on float32 channels, and starts the task.
 */
export default busTaskScript(udpDevice("Flow controller"), {
  item: "Create read task",
  channels: async (session, form) => {
    await add(session, form, "Add entry");
    await addField(session, form, "flow", floatBits(0));
    await selectMessage(session, form);
    await addField(session, form, "pressure", floatBits(32));
    await selectField(session, form, "flow");
  },
});
