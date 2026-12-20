// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, icd, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { createEntry, expectRefused, typeText } from "@/platform/icd/testutil";
import {
  awaitEditableForm,
  clickListButton,
  createTaskReadOnlyClient,
  findDetailsButton,
  preloadForms,
  renderTaskFormTab,
  selectFromDropdown,
} from "@/platform/task/testutil";

await preloadForms(CAN.Task.FORMS);

const client = createTestClient();

const NO_CAN_ID = "Message has no CAN identifier";

interface OpenedEntry {
  /** The tree item of the entry. */
  item: HTMLElement;
  bus: can.bus.Bus;
  key: task.Key;
  onStatuses: ReturnType<typeof vi.fn>;
}

/** Opens a new task on a bus with props, adds an entry, and leaves it selected. */
const addEntry = async (props: Partial<can.bus.New> = {}): Promise<OpenedEntry> => {
  const bus = await createBus(client, (await createBusRack(client)).key, props);
  const { key } = await client.tasks.create(
    {
      name: "read task",
      type: CAN.Task.READ_TYPE,
      config: CAN.Task.READ_SCHEMAS.config.parse({ device: bus.key, entries: [] }),
    },
    CAN.Task.READ_SCHEMAS,
  );
  const onStatuses = vi.fn();
  await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.READ_TYPE], {
    client,
    taskKey: key,
    onStatuses,
  });
  await awaitEditableForm();
  await clickListButton("Add entry");
  const item = await screen.findByRole("treeitem", { name: new RegExp(bus.name) });
  return { item, bus, key, onStatuses };
};

const retrieveConfig = async (key: task.Key): Promise<can.ReadConfig> =>
  (await client.tasks.retrieve({ key, schemas: CAN.Task.READ_SCHEMAS })).config;

const retrieveRequests = async (key: task.Key): Promise<can.Request[]> =>
  (await retrieveConfig(key)).entries[0].requests;

/** Adds a request to the open entry, and waits until the Core has saved count. */
const addRequest = async (key: task.Key, count: number): Promise<void> => {
  fireEvent.click(await findDetailsButton("Add request"));
  await waitFor(async () => expect(await retrieveRequests(key)).toHaveLength(count));
};

const checkbox = (name: string): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("checkbox", { name });

describe("CAN read task form", () => {
  it("should offer no start request or query on an entry, since a CAN bus sends frames", async () => {
    await addEntry();
    await findDetailsButton("Add request");
    expect(screen.queryByLabelText(/^Start request/)).toBeNull();
    expect(screen.queryByLabelText(/^Query/)).toBeNull();
  });

  it("should mark a new entry until its message has a CAN identifier", async () => {
    const { item } = await addEntry();
    fireEvent.click(await findDetailsButton("Add field"));
    await within(item).findByRole("img", { name: NO_CAN_ID });
    fireEvent.click(item);
    await selectFromDropdown("None", "CAN");
    await waitFor(() =>
      expect(within(item).queryByRole("img", { name: NO_CAN_ID })).toBeNull(),
    );
  });

  describe("requests", () => {
    it("should save a request for 8 bytes once a second, then each edit to it", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      expect((await retrieveRequests(key))[0]).toMatchObject({
        type: "frame",
        id: 0,
        extended: false,
        data: new Uint8Array(8),
        rate: 1,
      });
      await typeText(/^ID 1$/, "0x7DF");
      const data = await typeText(/^Data 1$/, "0x02010500 00000000");
      await typeText(/^Rate 1$/, "5");
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0]).toMatchObject({
          id: 0x7df,
          extended: false,
          data: new Uint8Array([0x02, 0x01, 0x05, 0, 0, 0, 0, 0]),
          rate: 5,
        }),
      );
      expect(data.value).toBe("02 01 05 00 00 00 00 00");
    });

    it("should keep each other request when one is removed", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      await addRequest(key, 2);
      await typeText(/^ID 2$/, "0x7E0");
      await waitFor(async () =>
        expect((await retrieveRequests(key)).map(({ id }) => id)).toEqual([0, 0x7e0]),
      );
      fireEvent.click(screen.getByRole("button", { name: "Remove request 1" }));
      await waitFor(async () =>
        expect((await retrieveRequests(key)).map(({ id }) => id)).toEqual([0x7e0]),
      );
    });

    it("should keep text that does not parse with its error, and save none of it", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      await expectRefused(
        await typeText(/^Data 1$/, "02 01 0"),
        "02 01 0",
        "Data must be pairs of hex digits, such as 02 01",
      );
      // The save of a later edit shows that the Core took nothing from the first.
      await typeText(/^Rate 1$/, "5");
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0]).toMatchObject({
          data: new Uint8Array(8),
          rate: 5,
        }),
      );
      const data = await typeText(/^Data 1$/, "01");
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0].data).toEqual(new Uint8Array([1])),
      );
      expect(data.getAttribute("aria-invalid")).not.toBe("true");
    });

    it("should keep a rate of 0 with its error, and save none of it", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      await expectRefused(
        await typeText(/^Rate 1$/, "0"),
        "0",
        "Rate must be greater than 0",
      );
      expect((await retrieveRequests(key))[0].rate).toBe(1);
      const rate = await typeText(/^Rate 1$/, "5");
      await waitFor(async () => expect((await retrieveRequests(key))[0].rate).toBe(5));
      expect(rate.getAttribute("aria-invalid")).not.toBe("true");
    });

    it("should keep the rest of a paste that holds a rate of 0", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      const id = await screen.findByLabelText(/^ID 1$/);
      fireEvent.focus(id);
      const clipboardData = new DataTransfer();
      clipboardData.setData(
        "text/plain",
        "0x7DF\tfalse\t02 01\t0\n0x7E0\tfalse\t02 02\t4",
      );
      // fireEvent.paste drops the text of a DataTransfer.
      fireEvent(
        id,
        new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
      );
      await waitFor(async () =>
        expect(await retrieveRequests(key)).toMatchObject([
          { id: 0x7df, data: new Uint8Array([2, 1]), rate: 1 },
          { id: 0x7e0, data: new Uint8Array([2, 2]), rate: 4 },
        ]),
      );
      await expectRefused(
        await screen.findByLabelText(/^Rate 1$/),
        "1",
        '"0" is not a valid value for Rate',
      );
    });

    it("should turn on Extended ID for an ID that only an extended frame holds", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      await typeText(/^ID 1$/, "0x18DB33F1");
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0]).toMatchObject({
          id: 0x18db33f1,
          extended: true,
        }),
      );
      expect(checkbox("Extended ID 1").checked).toBe(true);
    });

    it("should offer no CAN FD on a bus without it", async () => {
      const { key } = await addEntry();
      await addRequest(key, 1);
      expect(checkbox("Extended ID 1").checked).toBe(false);
      expect(screen.queryByRole("checkbox", { name: "CAN FD 1" })).toBeNull();
      expect(screen.queryByRole("checkbox", { name: "Bitrate switch 1" })).toBeNull();
    });

    it("should keep Bitrate switch only with CAN FD on a bus with CAN FD", async () => {
      const { key } = await addEntry({ fd: can.bus.fdZ.parse({}) });
      await addRequest(key, 1);
      fireEvent.click(checkbox("Bitrate switch 1"));
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0]).toMatchObject({
          fd: true,
          bitrateSwitched: true,
        }),
      );
      fireEvent.click(checkbox("CAN FD 1"));
      await waitFor(async () =>
        expect((await retrieveRequests(key))[0]).toMatchObject({
          fd: false,
          bitrateSwitched: false,
        }),
      );
    });

    it("should mark a CAN FD request after the bus loses CAN FD", async () => {
      const { bus, key } = await addEntry({ fd: can.bus.fdZ.parse({}) });
      await addRequest(key, 1);
      fireEvent.click(checkbox("CAN FD 1"));
      await waitFor(async () => expect((await retrieveRequests(key))[0].fd).toBe(true));
      await client.can.buses.dispatch(
        bus.key,
        can.bus.set({ path: ["fd"], value: undefined }),
      );
      await waitFor(() =>
        expect(checkbox("CAN FD 1").getAttribute("aria-invalid")).toBe("true"),
      );
    });

    it("should show why the Core refuses a request on a listen-only bus", async () => {
      const { bus, key, onStatuses } = await addEntry({ listenOnly: true });
      fireEvent.click(await findDetailsButton("Add request"));
      await waitFor(() =>
        expect(onStatuses.mock.calls.flat(2)).toContainEqual(
          expect.objectContaining({
            message: "Failed to save change",
            description: expect.stringContaining(
              `CAN bus ${bus.name} is listen-only, so a read task cannot send requests`,
            ),
          }),
        ),
      );
      expect(await retrieveRequests(key)).toEqual([]);
    });

    it("should show stored requests without their edit actions in preview", async () => {
      const bus = await createBus(client, (await createBusRack(client)).key);
      const payload = icd.binaryPayloadZ.parse({
        format: "binary",
        identifier: { type: "can", id: 0x7e8 },
        fields: [],
      });
      const requests = [
        { type: "frame", key: "a", id: 0x7df, data: new Uint8Array([2, 1, 5]) },
      ];
      const { key } = await client.tasks.create(
        {
          name: "read task",
          type: CAN.Task.READ_TYPE,
          config: CAN.Task.READ_SCHEMAS.config.parse({
            device: bus.key,
            entries: [{ ...(await createEntry(client, payload)), requests }],
          }),
        },
        CAN.Task.READ_SCHEMAS,
      );
      await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.READ_TYPE], {
        client,
        taskKey: key,
        as: await createTaskReadOnlyClient(client, [
          can.bus.TYPE_RESOURCE_ID,
          icd.TYPE_RESOURCE_ID,
        ]),
      });
      fireEvent.click(await screen.findByRole("treeitem"));
      await screen.findByText("02 01 05");
      expect(screen.queryByRole("button", { name: "Add request" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Remove request 1" })).toBeNull();
    });
  });
});
