// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { add, addField, details, PANES, selectMessage } from "./common/icd";
import { HTTP, INTEGRATIONS, serverTaskScript } from "./common/server";
import { choose, fieldItem, setText } from "./common/task";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/http/write-task` (Create an HTTP write task): create a write
 * task on a simulated pump controller, add a POST endpoint to `/api/control`, add a
 * setpoint field that sends the commands of a channel and a unit field that sends the
 * fixed value `psi`, and start the task.
 */
export default serverTaskScript(
  { ...HTTP, name: "Pump controller" },
  {
    item: "Create write task",
    area: PANES,
    channels: async (session, form) => {
      await add(session, form, "Add endpoint");
      const endpoint = details(form);
      await session.click(
        fieldItem(endpoint, "Method").getByText("POST", { exact: true }),
        { text: true },
      );
      await session.hold(300);
      await setText(session, endpoint, "Path", "/api/control");
      await addField(session, form, "setpoint");
      await selectMessage(session, form);
      await addField(session, form, "unit", async (s, field) => {
        await choose(s, field, "Type", "String");
        const source = field.getByRole("group", { name: "Source" });
        await s.click(source.getByRole("button", { name: "Value", exact: true }), {
          text: true,
        });
        await s.waitFor(fieldItem(field, "Value"));
        await s.hold(400);
        await setText(s, field, "Value", "psi");
      });
    },
  },
);
