// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture } from "@/index";

import { openDiscover } from "./common/mqtt";
import { MQTT, serverTaskScript } from "./common/server";
import { choose, setText } from "./common/task";

export const driver = true;
export const integrations = ["modbus"];

/**
 * Docs `reference/hardware/mqtt/write-task` (Create an MQTT write task): open Add
 * targets, add a command topic by name in its prompt, because a command topic publishes
 * nothing until a command arrives, set its pointer and type, add a field with a fixed
 * value, and start the task.
 */
export default serverTaskScript(MQTT, {
  item: "Create write task",
  channels: async (session, form) => {
    const dialog = await openDiscover(session, form, "Add targets");
    await session.waitFor(dialog.getByRole("treeitem").first());
    await session.hold(1500);
    await session.click(
      dialog.getByRole("button", { name: "Add a topic by name", exact: true }),
      { text: true },
    );
    session.endZoom();
    const topic = session.page.getByPlaceholder("Topic", { exact: true });
    await session.waitFor(topic);
    await session.type("plant/valve/set");
    await session.hold(500);
    await session.click(
      session.page.getByRole("button", { name: "Add", exact: true }),
      { zoom: false },
    );
    await session.waitForHidden(dialog);
    await capture.zoomCenter(
      session,
      form.locator(".console-task-channel-form-container"),
      1.35,
    );
    await session.hold(800);

    const addField = form
      .getByRole("button", { name: "Add field", exact: true })
      .first();
    await session.click(addField);
    await session.hold(600);
    await setText(session, form, "Name", "position");
    await setText(session, form, "Pointer", "/position");
    await choose(session, form, "Type", "Float");
    await session.click(
      form.getByRole("treeitem").getByText("plant/valve/set", { exact: true }).first(),
      { text: true },
    );
    await session.hold(600);
    await session.click(addField);
    await session.hold(600);
    await setText(session, form, "Name", "source");
    await setText(session, form, "Pointer", "/source");
    await choose(session, form, "Type", "String");
    await session.click(
      form
        .getByRole("group", { name: "Source" })
        .getByRole("button", { name: "Value", exact: true })
        .first(),
    );
    await session.hold(400);
    await setText(session, form, "Value", "synnax");
    await session.hold(600);
  },
});
