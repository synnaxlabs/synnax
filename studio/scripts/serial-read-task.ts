// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { busTaskScript, INTEGRATIONS, serialDevice } from "./common/bus";
import {
  add,
  addField,
  newMessage,
  selectField,
  selectMessage,
  setFraming,
} from "./common/icd";
import { setText } from "./common/task";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/serial/read-task` (Create a serial read task): read the
 * lines that a simulated scale sends, such as `12.47,g`. The shot adds an entry with a
 * new text message, sets a delimited framing in the ICD editor, adds a weight field and
 * a unit field, turns the unit off, and starts the task on the weight.
 */
export default busTaskScript(serialDevice("Scale"), {
  item: "Create read task",
  channels: async (session, form) => {
    await add(session, form, "Add entry");
    await newMessage(session, form, "text");
    await setFraming(session, form, { task: "Serial read task", type: "Delimited" });
    await selectMessage(session, form);
    await addField(session, form, "weight");
    await selectMessage(session, form);
    await addField(session, form, "unit", async (s, pane) => {
      await setText(s, pane, "Position", "1");
    });
    await session.click(form.getByRole("checkbox", { name: "Read unit" }));
    await session.hold(800);
    await selectField(session, form, "weight");
  },
});
