// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createCANDevice } from "@/feature/can/testutil";
import {
  awaitEditableForm,
  findDetailsButton,
  findListButton,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

preloadForms(CAN.Task.FORMS);

const client = createTestClient();

describe("CAN read task form", () => {
  it("should offer no poll on an entry, since a CAN device sends on its own", async () => {
    const dev = await createCANDevice(client);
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
    fireEvent.click(await findListButton("Add entry"));
    await screen.findByRole("treeitem", { name: new RegExp(dev.name) });
    await findDetailsButton("Add message");
    expect(screen.queryByLabelText(/^Query/)).toBeNull();
    expect(screen.queryByLabelText(/^Rate/)).toBeNull();
  });
});
