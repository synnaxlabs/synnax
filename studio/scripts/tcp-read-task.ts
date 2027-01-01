// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript, INTEGRATIONS, tcpDevice } from "./common/bus";
import {
  add,
  addField,
  newMessage,
  readByTag,
  selectField,
  selectMessage,
  setFraming,
} from "./common/icd";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/tcp/read-task` (Create a TCP read task): read the lines that
 * a simulated gas analyzer sends, such as `O2=20.9,CO2=0.04`. The shot adds an entry
 * with a new text message, sets a framing delimited by `\r\n` in the ICD editor, adds
 * an O2 and a CO2 field read by tag, and starts the task.
 */
export default busTaskScript(tcpDevice("Analyzer"), {
  item: "Create read task",
  channels: async (session, form) => {
    await add(session, form, "Add entry");
    await newMessage(session, form, "text");
    await setFraming(session, form, {
      task: "TCP read task",
      type: "Delimited",
      delimiter: "\\r\\n",
    });
    await selectMessage(session, form);
    await addField(session, form, "o2", readByTag("O2="));
    await selectMessage(session, form);
    await addField(session, form, "co2", readByTag("CO2="));
    await selectField(session, form, "o2");
  },
});
