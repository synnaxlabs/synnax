// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture, fixtures } from "@/index";

import { submitPicks } from "./common/picker";
import { KAFKA, serverTaskScript } from "./common/server";
import { choose, setText } from "./common/task";

export const driver = true;
export const integrations = ["modbus"];

const record = serverTaskScript(KAFKA, {
  item: "Create write task",
  channels: async (session, form) => {
    const { page } = session;
    await session.click(
      form.getByRole("button", { name: "Add targets", exact: true }).first(),
    );
    const search = page.getByPlaceholder("Search topics", { exact: true });
    const dialog = page.locator(capture.MODAL).filter({ has: search }).first();
    await session.waitFor(dialog);
    await session.zoom(dialog);
    const check = dialog.getByRole("checkbox", {
      name: "Pick synnax-samples",
      exact: true,
    });
    await session.waitFor(check);
    await session.hold(1200);
    await session.click(check);
    await session.hold(800);
    await submitPicks(session, dialog, form, "Add 1 target");
    await setText(session, form, "Record key", "pump-1");
    const addField = form
      .getByRole("button", { name: "Add field", exact: true })
      .first();
    await session.click(addField);
    await session.hold(600);
    await setText(session, form, "Name", "speed");
    await setText(session, form, "Pointer", "/speed");
    await choose(session, form, "Type", "Float");
    await session.click(
      form.getByRole("treeitem").getByText("pump-1", { exact: true }).first(),
      { text: true },
    );
    await session.hold(600);
    await session.click(addField);
    await session.hold(600);
    await setText(session, form, "Name", "unit");
    await setText(session, form, "Pointer", "/unit");
    await choose(session, form, "Type", "String");
    await session.click(
      form
        .getByRole("group", { name: "Source" })
        .getByRole("button", { name: "Value", exact: true })
        .first(),
    );
    await session.hold(400);
    await setText(session, form, "Value", "rpm");
    await session.hold(600);
  },
});

/**
 * Docs `reference/hardware/kafka/write-task` (Create a Kafka write task): pick a topic
 * as a target, set its record key, add a command field and a fixed-value field, and
 * start the task.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const telemetry = await fixtures.sineTelemetry({ prefix: "oven" });
  try {
    await record(session);
  } finally {
    await telemetry.stop();
  }
};
