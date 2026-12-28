// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { createEntry, expectRefused, typeText } from "@/platform/icd/testutil";
import {
  awaitEditableForm,
  clickListButton,
  deployAndAwaitTask,
  findDetailsButton,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

await preloadForms(CAN.Task.FORMS);

const client = createTestClient();

const NO_CAN_ID = "Message has no CAN identifier";

/** The key of the task that the last call to addEntry opened. */
let taskKey = "";

/**
 * Opens a new CAN read task on a bus with props, adds an entry, and returns the entry's
 * tree item.
 */
const addEntry = async (props: Partial<can.bus.New> = {}): Promise<HTMLElement> => {
  const dev = await createBus(client, (await createBusRack(client)).key, props);
  const draft = await client.tasks.create(
    {
      name: `read task ${id.create()}`,
      type: CAN.Task.READ_TYPE,
      config: CAN.Task.READ_SCHEMAS.config.parse({ device: dev.key, entries: [] }),
    },
    CAN.Task.READ_SCHEMAS,
  );
  taskKey = draft.key;
  await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.READ_TYPE], {
    client,
    taskKey: draft.key,
  });
  await awaitEditableForm();
  await clickListButton("Add entry");
  return await screen.findByRole("treeitem", { name: new RegExp(dev.name) });
};

/** @returns the entries of the task that addEntry opened, once one has a request. */
const awaitRequest = async () =>
  await waitFor(async () => {
    const { entries } = (
      await client.tasks.retrieve({ key: taskKey, schemas: CAN.Task.READ_SCHEMAS })
    ).config;
    expect(entries[0].requests).toHaveLength(1);
    return entries;
  });

describe("CAN read task form", () => {
  it("should start after an edit of the bus in the same session", async () => {
    const { key: rack } = await createBusRack(client);
    const { key: device } = await createBus(client, rack);
    const payload = icd.binaryPayloadZ.parse({
      format: "binary",
      identifier: { type: "can", id: 0x100 },
      fields: [
        icd.unsignedBinaryFieldZ.parse({
          kind: "unsigned",
          name: "pressure",
          bitLength: 8,
        }),
      ],
    });
    const draft = await client.tasks.create(
      {
        name: uniqueName("can_read"),
        type: CAN.Task.READ_TYPE,
        config: CAN.Task.READ_SCHEMAS.config.parse({
          device,
          entries: [await createEntry(client, payload)],
        }),
      },
      CAN.Task.READ_SCHEMAS,
    );
    const { container } = await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.READ_TYPE], {
      client,
      taskKey: draft.key,
    });
    await awaitEditableForm();
    await client.can.buses.dispatch(
      device,
      can.bus.set({ path: ["name"], value: uniqueName("can_bus") }),
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      CAN.Task.READ_SCHEMAS,
    );
    const { channel } = config.entries[0].messages[0].bindings[0];
    await expect(client.channels.retrieve(channel)).resolves.toMatchObject({
      key: channel,
    });
  });

  it("should make a request from a typed CAN ID and bytes", async () => {
    await addEntry();
    await typeText(/^Add request bytes/, "7df#02 01 0D");
    const [entry] = await awaitRequest();
    const { messages } = await client.icds.retrieve(entry.icd);
    const made = messages.find((m) => m.key === entry.requests[0].message.message);
    expect(made?.replies).toEqual([entry.messages[0].message]);
    expect(made?.payload).toMatchObject({
      format: "binary",
      identifier: { type: "can", id: 0x7df, extended: false, fd: false },
      fields: [{ default: "2" }, { default: "1" }, { default: "13" }],
    });
    expect(
      await screen.findByLabelText<HTMLInputElement>(/^Request 1 bytes/),
    ).toHaveValue("7DF#02 01 0D");
  });

  it("should make a CAN FD request with an extended ID that switches its bitrate", async () => {
    await addEntry({ fd: { dataBitrate: 2_000_000 } });
    await typeText(/^Add request bytes/, "18DB33F1##1 02 01 0D");
    const [entry] = await awaitRequest();
    const { messages } = await client.icds.retrieve(entry.icd);
    const made = messages.find((m) => m.key === entry.requests[0].message.message);
    expect(made?.payload).toMatchObject({
      identifier: { id: 0x18db33f1, extended: true, fd: true, bitrateSwitched: true },
    });
  });

  it("should refuse bytes with no CAN ID, and add no request", async () => {
    await addEntry();
    await expectRefused(
      await typeText(/^Add request bytes/, "02 01 0D"),
      "02 01 0D",
      "A CAN frame must be an ID and bytes, such as 7DF#02 01 0D",
    );
    const { entries } = (
      await client.tasks.retrieve({ key: taskKey, schemas: CAN.Task.READ_SCHEMAS })
    ).config;
    expect(entries[0].requests).toEqual([]);
  });

  it("should refuse a standard CAN ID past 11 bits", async () => {
    await addEntry();
    await expectRefused(
      await typeText(/^Add request bytes/, "800#01"),
      "800#01",
      "An 11-bit CAN ID is at most 7FF",
    );
  });

  it("should mark a new entry until its message has a CAN identifier", async () => {
    const item = await addEntry();
    fireEvent.click(await findDetailsButton("Add field"));
    await within(item).findByRole("img", { name: NO_CAN_ID });
    fireEvent.click(item);
    const trigger = await screen.findByRole("button", { name: /^Identifier/ });
    await act(async () => fireEvent.click(trigger));
    const dialog = await waitFor(() => screen.getAllByRole("dialog").at(-1));
    assertDefined(dialog, "no dialog of the identifier");
    const option = await within(dialog).findByText("CAN");
    await act(async () => fireEvent.click(option));
    await waitFor(() =>
      expect(within(item).queryByRole("img", { name: NO_CAN_ID })).toBeNull(),
    );
  });
});
