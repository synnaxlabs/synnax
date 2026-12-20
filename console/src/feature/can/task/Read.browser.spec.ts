// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import {
  awaitEditableForm,
  clickListButton,
  expectRedeployTooltip,
  findDetailsButton,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";

await preloadForms(CAN.Task.FORMS);

const client = createTestClient();

const NO_CAN_ID = "Message has no CAN identifier";

/** Opens a new CAN read task with no entry on a new bus. */
const renderRead = async () => {
  const dev = await createBus(client, (await createBusRack(client)).key);
  const draft = await client.tasks.create(
    {
      name: "read task",
      type: CAN.Task.READ_TYPE,
      config: CAN.Task.READ_SCHEMAS.config.parse({ device: dev.key, entries: [] }),
    },
    CAN.Task.READ_SCHEMAS,
  );
  await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.READ_TYPE], {
    client,
    taskKey: draft.key,
  });
  await awaitEditableForm();
  return { dev, draft };
};

/** Opens a new CAN read task, adds an entry, and returns the entry's tree item. */
const addEntry = async (): Promise<HTMLElement> => {
  const { dev } = await renderRead();
  await clickListButton("Add entry");
  return await screen.findByRole("treeitem", { name: new RegExp(dev.name) });
};

describe("CAN read task form", () => {
  it("should offer no start request or poll on an entry, since a CAN device sends on its own", async () => {
    await addEntry();
    await findDetailsButton("Add message");
    expect(screen.queryByLabelText(/^Start request/)).toBeNull();
    expect(screen.queryByLabelText(/^Query/)).toBeNull();
    expect(screen.queryByLabelText(/^Rate/)).toBeNull();
  });

  it("should mark a new entry until its message has a CAN identifier", async () => {
    const item = await addEntry();
    fireEvent.click(await findDetailsButton("Add field"));
    await within(item).findByRole("img", { name: NO_CAN_ID });
    fireEvent.click(item);
    await selectFromDropdown("None", "CAN");
    await waitFor(() =>
      expect(within(item).queryByRole("img", { name: NO_CAN_ID })).toBeNull(),
    );
  });

  it("should name the bus in the redeploy tooltip", async () => {
    const { dev, draft } = await renderRead();
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task or the bus ${dev.name} changed since deploy. Redeploy to apply.`,
    );
  });
});
