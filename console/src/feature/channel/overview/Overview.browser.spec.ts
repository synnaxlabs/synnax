// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  labjack,
  PathError,
  type rack,
  task,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { preloadOverview, renderOverview } from "@/feature/channel/overview/testutil";
import { createReadTask, createVirtualChannel } from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findButton, isModalDrawn } from "@/platform/modals/testutil";
import { createTaskStatus } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import {
  awaitTextEditingElement,
  queryIcon,
  resolveFocusedTab,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

await preloadOverview();

const ITEMS: Tree.Items = {
  task: Tree.createItem({ typeName: "Task", useOnSelect: () => () => {} }),
  labjack_device: Tree.createItem({ typeName: "LabJack device" }),
};

const createChannel = async (description = ""): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    description,
  });

const createLabJack = async (rackKey: rack.Key) =>
  await client.labjack.devices.create({
    rack: rackKey,
    name: uniqueName("daq"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
    ports: { model: "t7" },
  });

/** Creates a LabJack read that reads the channel at AIN0. */
const createLabJackRead = async (ch: channel.Channel, disabled = false) => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const device = await createLabJack(rack.key);
  const tsk = await rack.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: {
      device: device.key,
      channels: [{ type: "analog", key: "0", channel: ch.key, port: "AIN0", disabled }],
    },
  });
  return { device, tsk };
};

/** Creates a Modbus write that drives a coil with the channel. */
const createWriteTask = async (ch: channel.Channel): Promise<task.Task> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const server = await client.modbus.servers.create({
    rack: rack.key,
    name: uniqueName("plc"),
    connection: { transport: "tcp", address: { host: "127.0.0.1", port: 502 } },
  });
  return await rack.createTask({
    name: uniqueName("write"),
    type: "modbus_write",
    config: {
      device: server.key,
      channels: [{ type: "coil", key: "0", channel: ch.key, address: 3 }],
    },
  });
};

const read = async (key: channel.Key): Promise<channel.Channel> =>
  await createTestClient().channels.retrieve(key);

/** Returns the box of the section with the title. */
const findSection = async (title: string): Promise<HTMLElement> => {
  const box = (await screen.findByRole("button", { name: title })).closest<HTMLElement>(
    ".console-section",
  );
  assertDefined(box);
  return box;
};

const querySection = (title: string): HTMLElement | null =>
  screen.queryByRole("button", { name: title });

/** Returns the entry of the record in its section. */
const findEntry = async (section: string, name: string): Promise<HTMLElement> => {
  const entry = (
    await within(await findSection(section)).findByText(name)
  ).closest<HTMLElement>(".console-channel-overview__entry");
  assertDefined(entry);
  return entry;
};

const findName = async (): Promise<HTMLInputElement> =>
  await screen.findByRole<HTMLInputElement>("textbox", { name: "Name" });

const findDescription = async (): Promise<HTMLTextAreaElement> =>
  await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Description" });

/** Types the text over the text of the field, then leaves the field. */
const fill = async (
  input: HTMLInputElement | HTMLTextAreaElement,
  text: string,
): Promise<void> => {
  await userEvent.fill(input, text);
  await userEvent.keyboard("{Tab}");
};

const typeTrigger = (type: string): HTMLElement =>
  screen.getByRole("button", { name: `Data type ${type}` });

const pickType = async (from: string, to: string): Promise<void> => {
  fireEvent.click(typeTrigger(from));
  fireEvent.click(await screen.findByText(to));
};

const RUNNING_NOTE =
  "A running task writes the new type after its next deploy. A running automation reads and writes the old type until its next deploy.";

describe("Channel.Overview", () => {
  describe("sources", () => {
    it("should name the task, the device, and the port that a channel comes from", async () => {
      const ch = await createChannel();
      const { device, tsk } = await createLabJackRead(ch);
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(entry.textContent).toContain(`${device.name} AIN0`));
      expect(entry.textContent).not.toContain("disabled");
      expect(querySection("Output")).toBeNull();
    });

    it("should say that the channel is disabled in its task", async () => {
      const ch = await createChannel();
      const { tsk } = await createLabJackRead(ch, true);
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(entry.textContent).toContain("AIN0, disabled"));
    });

    it("should list each task that writes the channel", async () => {
      const ch = await createChannel();
      const { tsk } = await createLabJackRead(ch);
      const other = await createReadTask(client, [ch.key]);
      await renderOverview(ch.key, { items: ITEMS });
      await findEntry("Source", tsk.name);
      expect((await findEntry("Source", other.name)).textContent).toContain("Coil 0");
    });

    it("should open a task from its entry", async () => {
      const ch = await createChannel();
      const { tsk } = await createLabJackRead(ch);
      const onOpen = vi.fn();
      await renderOverview(ch.key, {
        items: { task: Tree.createItem({ useOnSelect: () => onOpen }) },
      });
      fireEvent.click(await findEntry("Source", tsk.name));
      expect(onOpen).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ id: task.resourceID(tsk.key), name: tsk.name }),
      );
    });

    it("should mark a running task whose changes are not deployed", async () => {
      const ch = await createChannel();
      const { tsk } = await createLabJackRead(ch);
      const report = async (configHash: string) =>
        await client.statuses.set(
          createTaskStatus({
            owner: task.resourceID(tsk.key),
            details: { running: true, configHash, rack: tsk.rack },
          }),
        );
      await report("stale");
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(queryIcon(entry, "refresh")).not.toBeNull());
      await report(tsk.configHash);
      await waitFor(() => expect(queryIcon(entry, "refresh")).toBeNull());
    });

    it("should show the device that keeps the channel once no task names it", async () => {
      const ch = await createChannel();
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const device = await createLabJack(rack.key);
      await client.labjack.devices.dispatch(
        device.key,
        labjack.device.set({
          path: ["ports", "digital_input"],
          value: { DIO2: ch.key },
        }),
      );
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", device.name);
      expect(entry.textContent).toContain("LabJack device");
      expect(entry.tagName).toBe("DIV");
    });

    it("should list a device that keeps the channel after its task moved under Used by", async () => {
      const ch = await createChannel();
      const { device, tsk } = await createLabJackRead(ch);
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const old = await createLabJack(rack.key);
      await client.labjack.devices.dispatch(
        old.key,
        labjack.device.set({
          path: ["ports", "analog_input"],
          value: { AIN0: ch.key },
        }),
      );
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(entry.textContent).toContain(device.name));
      expect(entry.textContent).not.toContain(old.name);
      const usedBy = within(await findSection("Used by"));
      await usedBy.findByText(old.name);
      expect(usedBy.queryByText("Written by")).toBeNull();
    });

    it("should leave the device of its task out of Source and Used by", async () => {
      const ch = await createChannel();
      const { device, tsk } = await createLabJackRead(ch);
      await client.labjack.devices.dispatch(
        device.key,
        labjack.device.set({
          path: ["ports", "analog_input"],
          value: { AIN0: ch.key },
        }),
      );
      const [{ uses }] = await createTestClient().channels.retrieve({
        where: { key: { eq: ch.key } },
        includeUses: true,
      });
      expect(uses?.map(({ id }) => id.type).sort()).toEqual(["labjack_device", "task"]);
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(entry.textContent).toContain(device.name));
      expect(screen.queryByText("LabJack device")).toBeNull();
      await within(await findSection("Used by")).findByText(
        "Nothing uses this channel.",
      );
    });

    it("should show the camera that writes a video channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("video"),
        dataType: DataType.VIDEO,
        virtual: true,
      });
      const rack = await client.racks.create({
        name: uniqueName("rack"),
        integrations: ["rtsp"],
      });
      const camera = await client.rtsp.cameras.create({
        rack: rack.key,
        name: uniqueName("camera"),
        address: { host: "10.0.0.5", port: 554 },
        reads: [{ path: "/main", channel: ch.key }],
      });
      await renderOverview(ch.key, { items: ITEMS });
      await findEntry("Source", camera.name);
    });

    it("should show the automation that writes a channel with no other writer", async () => {
      const [input, output] = await Promise.all([createChannel(), createChannel()]);
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${input.name} * 2.0 -> ${output.name}` },
        },
      });
      await renderOverview(output.key, { items: ITEMS });
      await findEntry("Source", program.name);
    });

    it("should follow a port change of the task", async () => {
      const ch = await createChannel();
      const { device, tsk } = await createLabJackRead(ch);
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", tsk.name);
      await waitFor(() => expect(entry.textContent).toContain("AIN0"));
      await client.tasks.configure({
        key: tsk.key,
        name: tsk.name,
        type: "labjack_read",
        config: {
          device: device.key,
          channels: [{ type: "analog", key: "0", channel: ch.key, port: "AIN5" }],
        },
      });
      await waitFor(() => expect(entry.textContent).toContain("AIN5"));
    });

    it("should show the task that writes a command to a device as an output", async () => {
      const ch = await createChannel();
      const tsk = await createWriteTask(ch);
      await renderOverview(ch.key, { items: ITEMS });
      expect((await findEntry("Output", tsk.name)).textContent).toContain("Coil 3");
      expect(querySection("Source")).toBeNull();
    });

    it("should show no source for a channel that nothing stored writes", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key, { items: ITEMS });
      // The uses answer both sections, so an answered list proves the source is absent.
      await findSection("Used by");
      expect(querySection("Source")).toBeNull();
      expect(querySection("Output")).toBeNull();
      expect(querySection("Calculation")).toBeNull();
    });

    it("should show the expression of a calculated channel and open its editor", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderOverview(ch.key, { items: ITEMS });
      const section = await findSection("Calculation");
      await waitFor(() => expect(section.textContent).toContain("return 1"));
      expect(querySection("Source")).toBeNull();
      const edit = queryIcon(section, "edit")?.closest("button");
      assertDefined(edit);
      await act(async () => fireEvent.click(edit));
      await waitFor(() => expect(isModalDrawn()).toBe(true));
    });
  });

  describe("name", () => {
    it("should rename the channel when the name loses focus", async () => {
      const ch = await createChannel("Kept");
      await renderOverview(ch.key);
      const input = await findName();
      expect(input.value).toBe(ch.name);
      const name = uniqueName("renamed");
      await fill(input, name);
      await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
      expect((await read(ch.key)).description).toBe("Kept");
      expect(input.value).toBe(name);
    });

    it("should keep the name when the field is cleared", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findName();
      await fill(input, "");
      expect(input.value).toBe(ch.name);
      expect((await read(ch.key)).name).toBe(ch.name);
    });

    it("should save a name that Arc writes in quotes", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const name = `${uniqueName("tank")} pressure-01`;
      await fill(await findName(), name);
      await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
    });

    it("should refuse a name with a dot at its field", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findName();
      await fill(input, "tank.pressure");
      const shown =
        "Name 'tank.pressure' must hold a visible character, and no '.' or " +
        "invisible character";
      await screen.findByText(shown);
      expect(input.value).toBe("tank.pressure");
      expect((await read(ch.key)).name).toBe(ch.name);
    });

    it("should show a taken name at its field with no plan, in the words of a new channel", async () => {
      const taken = await createChannel();
      const ch = await createChannel();
      // A plan of the rename would list this calculation, since it reads the channel.
      const calc = uniqueName("calc");
      await newCalculatedChannel(client, `return ${ch.name} * 2`, calc);
      const refused: unknown = await client.channels
        .create({ name: taken.name, dataType: DataType.FLOAT32, virtual: true })
        .catch((e: unknown) => e);
      if (!PathError.matchExact(refused)) throw new Error("the create passed");
      const { statuses } = await renderOverview(ch.key);
      const input = await findName();
      await fill(input, taken.name);
      const shown = `A channel named ${taken.name} already exists`;
      expect(shown.toLowerCase()).toBe(refused.error.message.toLowerCase());
      await screen.findByText(shown);
      expect(input.value).toBe(taken.name);
      expect(
        screen.queryByText(`Rename channel ${ch.name} to ${taken.name}`),
      ).toBeNull();
      expect(statuses()).toEqual([]);
      expect((await read(ch.key)).name).toBe(ch.name);
    });

    it("should drop the refusal once the stored name is typed again", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findName();
      await fill(input, "tank.pressure");
      const message = await screen.findByText(/must hold a visible character/);
      await fill(input, ch.name);
      await waitFor(() => expect(message).not.toBeInTheDocument());
      expect(input.value).toBe(ch.name);
    });

    describe("a rename that touches a calculation", () => {
      const openPlan = async (rename: (name: string) => Promise<void>) => {
        const ch = await createChannel();
        const calc = await newCalculatedChannel(
          client,
          `return ${ch.name} * 2`,
          uniqueName("calc"),
        );
        await renderOverview(ch.key);
        const name = uniqueName("renamed");
        await rename(name);
        const title = `Rename channel ${ch.name} to ${name}`;
        const plan = (await screen.findByText(title)).closest("dialog");
        assertDefined(plan);
        await within(plan).findByText(calc.name);
        const press = async (button: string): Promise<void> => {
          await waitFor(() => expect(isModalDrawn()).toBe(true));
          await act(async () => fireEvent.click(findButton(button)));
          await waitFor(() => expect(screen.queryByText(title)).toBeNull());
        };
        return { ch, name, press };
      };

      const fromPage = async (name: string): Promise<void> =>
        await fill(await findName(), name);

      const fromTab = async (name: string): Promise<void> => {
        const tab = screen.getByRole("tab");
        const text = tab.querySelector("[id]");
        assertDefined(text);
        await userEvent.dblClick(text);
        await userEvent.fill(await awaitTextEditingElement(), name);
        await userEvent.keyboard("{Enter}");
      };

      it.each([
        ["page", fromPage],
        ["tab", fromTab],
      ])(
        "should change nothing when a rename from the %s is cancelled",
        async (_, rename) => {
          const { ch, press } = await openPlan(rename);
          await press("Cancel");
          expect((await findName()).value).toBe(ch.name);
          await waitFor(() =>
            expect(screen.getByRole("tab")).toHaveTextContent(ch.name),
          );
          expect((await read(ch.key)).name).toBe(ch.name);
        },
      );

      it.each([
        ["page", fromPage],
        ["tab", fromTab],
      ])("should rename from the %s once confirmed", async (_, rename) => {
        const { ch, name, press } = await openPlan(rename);
        await press("Rename");
        await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
        await waitFor(() => expect(screen.getByRole("tab")).toHaveTextContent(name));
        expect((await findName()).value).toBe(name);
      });
    });
  });

  describe("description", () => {
    it("should show the stored description and save an edit without its outer white space", async () => {
      const ch = await createChannel("Old text");
      await renderOverview(ch.key);
      const input = await findDescription();
      expect(input.value).toBe("Old text");
      await fill(input, "  Pressure at the inlet\n");
      await waitFor(async () =>
        expect((await read(ch.key)).description).toBe("Pressure at the inlet"),
      );
      await waitFor(() => expect(input.value).toBe("Pressure at the inlet"));
    });

    it("should add a line on Enter and save on Mod+Enter", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findDescription();
      await userEvent.click(input);
      await userEvent.keyboard("one{Enter}two");
      expect(input.value).toBe("one\ntwo");
      expect((await read(ch.key)).description).toBe("");
      await userEvent.keyboard("{Control>}{Enter}{/Control}");
      await waitFor(async () =>
        expect((await read(ch.key)).description).toBe("one\ntwo"),
      );
    });

    it("should remove the description when the field is cleared", async () => {
      const ch = await createChannel("Old text");
      await renderOverview(ch.key);
      await fill(await findDescription(), "   ");
      await waitFor(async () => expect((await read(ch.key)).description).toBe(""));
    });

    it("should discard the typed text on Escape", async () => {
      const ch = await createChannel("Kept");
      await renderOverview(ch.key);
      const input = await findDescription();
      await userEvent.fill(input, "Discarded");
      await userEvent.keyboard("{Escape}");
      expect(input.value).toBe("Kept");
      expect(input).not.toHaveFocus();
      expect((await read(ch.key)).description).toBe("Kept");
    });

    it("should refuse a description past the cap at its field", async () => {
      const ch = await createChannel("Kept");
      await renderOverview(ch.key);
      const input = await findDescription();
      const long = "a".repeat(1025);
      await fill(input, long);
      await screen.findByText("Description must be at most 1024 characters long");
      expect(input.value).toBe(long);
      expect((await read(ch.key)).description).toBe("Kept");
    });

    it("should keep the typed description when the save fails", async () => {
      const ch = await createChannel("Kept");
      const as = createTestClient();
      vi.spyOn(as.channels, "dispatch").mockRejectedValueOnce(new Error("no answer"));
      await renderOverview(ch.key, { as });
      const input = await findDescription();
      await fill(input, "Tank outlet");
      const note = "Not saved. Edit the description to try again.";
      await screen.findByText(note);
      expect(input.value).toBe("Tank outlet");
      expect((await read(ch.key)).description).toBe("Kept");
      await fill(input, "Tank outlet, 200 bar");
      await waitFor(async () =>
        expect((await read(ch.key)).description).toBe("Tank outlet, 200 bar"),
      );
      await waitFor(() => expect(screen.queryByText(note)).toBeNull());
      expect(input.value).toBe("Tank outlet, 200 bar");
    });

    it("should save a description at the cap with white space around it", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      await fill(await findDescription(), ` ${"a".repeat(1024)}\n`);
      await waitFor(async () =>
        expect((await read(ch.key)).description).toBe("a".repeat(1024)),
      );
    });

    it("should wrap and grow with its text, then scroll past the cap", async () => {
      await renderOverview((await createChannel()).key);
      const input = await findDescription();
      const box = () => input.getBoundingClientRect();
      const lines = (count: number): string =>
        Array.from({ length: count }, (_, i) => `Line ${i}`).join("\n");
      const { height, width } = box();
      await userEvent.fill(input, "a".repeat(1000));
      expect(box().width).toBe(width);
      expect(input.scrollWidth).toBe(input.clientWidth);
      await userEvent.fill(input, lines(12));
      await waitFor(() => expect(box().height).toBeGreaterThan(height));
      await userEvent.fill(input, lines(100));
      await waitFor(() =>
        expect(input.scrollHeight).toBeGreaterThan(input.clientHeight),
      );
      const capped = box().height;
      await userEvent.fill(input, lines(200));
      expect(box().height).toBe(capped);
    });
  });

  describe("data type", () => {
    it.each([
      ["stored", false, `Stored samples keep their data type. ${RUNNING_NOTE}`],
      ["virtual", true, RUNNING_NOTE],
    ])(
      "should say what a new type of a %s channel changes, and save it on confirm",
      async (_, virtual, note) => {
        const ch = await client.channels.create({
          name: uniqueName("ch"),
          dataType: DataType.FLOAT32,
          virtual,
          description: "Kept",
        });
        await renderOverview(ch.key);
        await findSection("Details");
        await pickType("float32", "float64");
        await screen.findByText(note);
        expect((await read(ch.key)).dataType.equals(DataType.FLOAT32)).toBe(true);
        fireEvent.click(screen.getByRole("button", { name: "Change data type" }));
        await waitFor(async () => {
          const stored = await read(ch.key);
          expect(stored.dataType.equals(DataType.FLOAT64)).toBe(true);
          expect(stored.description).toBe("Kept");
        });
        await waitFor(() => expect(typeTrigger("float64")).toBeVisible());
        expect(screen.queryByText(note)).toBeNull();
      },
    );

    it("should keep the data type when the change is cancelled", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      await findSection("Details");
      await pickType("float32", "float64");
      fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(typeTrigger("float32")).toBeVisible());
      expect((await read(ch.key)).dataType.equals(DataType.FLOAT32)).toBe(true);
    });

    it("should keep the picked type when the change fails", async () => {
      const ch = await createChannel();
      const as = createTestClient();
      const dispatch = vi
        .spyOn(as.channels, "dispatch")
        .mockRejectedValueOnce(new Error("no answer"));
      await renderOverview(ch.key, { as });
      await findSection("Details");
      await pickType("float32", "float64");
      const change = await screen.findByRole("button", { name: "Change data type" });
      fireEvent.click(change);
      await waitFor(() => expect(dispatch).toHaveBeenCalledOnce());
      await waitFor(() => expect(change).toBeEnabled());
      expect(typeTrigger("float64")).toBeVisible();
      fireEvent.click(change);
      await waitFor(async () =>
        expect((await read(ch.key)).dataType.equals(DataType.FLOAT64)).toBe(true),
      );
      await waitFor(() => expect(change).not.toBeInTheDocument());
    });

    it("should change a channel to video", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      await findSection("Details");
      await pickType("float32", "Video");
      fireEvent.click(await screen.findByRole("button", { name: "Change data type" }));
      await waitFor(async () =>
        expect((await read(ch.key)).dataType.equals(DataType.VIDEO)).toBe(true),
      );
    });

    it("should lock the data type of a calculated channel and say why", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderOverview(ch.key);
      await screen.findByText("The calculation sets the data type.");
      expect(typeTrigger("int64")).toHaveAttribute("aria-disabled", "true");
    });

    it("should lock the data type of a calculated channel whose calculation the user cannot read", async () => {
      const { key } = await createTestCalculatedChannel(client);
      const as = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0), { type: "panel", key: "" }],
        actions: ["retrieve", "update"],
      });
      expect(
        channel.isCalculationReadable((await as.channels.retrieve(key)).payload),
      ).toBe(false);
      await renderOverview(key, { as });
      await screen.findByText("The calculation sets the data type.");
      expect(typeTrigger("int64")).toHaveAttribute("aria-disabled", "true");
      expect(querySection("Calculation")).toBeNull();
    });
  });

  describe("folder", () => {
    it("should name the project of a channel in no folder", async () => {
      const project = await client.projects.create({ name: uniqueName("project") });
      onTestFinished(async () => await client.projects.delete(project.key));
      const ch = await client.channels.create({
        name: uniqueName("held"),
        dataType: DataType.FLOAT32,
        virtual: true,
        project: project.key,
      });
      await renderOverview(ch.key);
      expect(await screen.findByText(project.name)).toBeVisible();
    });

    it("should say that a channel in no folder and no project is global", async () => {
      await renderOverview((await createChannel()).key);
      expect(await screen.findByText("Global")).toBeVisible();
    });

    it("should move the channel to the folder that the user picks", async () => {
      const folder = await client.groups.create({
        name: `folder_${uniqueToken()}`,
        scope: "channel",
      });
      const ch = await createChannel();
      await renderOverview(ch.key);
      fireEvent.click(await screen.findByRole("button", { name: /^Folder/ }));
      // The list draws only the folders in view, and the Core can hold many.
      await userEvent.fill(
        await screen.findByPlaceholderText("Search folders..."),
        folder.name,
      );
      fireEvent.click(await screen.findByText(folder.name));
      await waitFor(async () => expect((await read(ch.key)).group).toBe(folder.key));
      await waitFor(() =>
        expect(screen.getByRole("button", { name: /^Folder/ })).toHaveTextContent(
          folder.name,
        ),
      );
    });
  });

  describe("access", () => {
    const expectReadOnly = async (ch: channel.Channel): Promise<void> => {
      expect(await findName()).toBeDisabled();
      await findSection("Details");
      expect(screen.getByRole("button", { name: /^Data type/ })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      expect(screen.queryByRole("textbox", { name: "Description" })).toBeNull();
      expect(screen.queryByRole("button", { name: /^Folder/ })).toBeNull();
      fireEvent.doubleClick(within(screen.getByRole("tab")).getByText(ch.name));
      expect(document.querySelector('[contenteditable="true"]')).toBeNull();
    };

    it("should be read only for a built-in channel", async () => {
      await renderOverview((await client.channels.retrieve("sy_task_cmd")).key);
      await expectReadOnly(await client.channels.retrieve("sy_task_cmd"));
    });

    it("should be read only for a user who may not update channels", async () => {
      const ch = await createChannel("Inlet pressure");
      const as = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0), { type: "panel", key: "" }],
        actions: ["retrieve"],
      });
      await renderOverview(ch.key, { as });
      await expectReadOnly(ch);
      expect(screen.getByText("Inlet pressure")).toBeVisible();
    });
  });

  it.each([
    ["Plot", "stored", "lineplot", false],
    ["Log", "virtual", "log", true],
  ])("should open a new %s of a %s channel", async (label, _, type, virtual) => {
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual,
    });
    const { store } = await renderOverview(ch.key);
    fireEvent.click(await screen.findByRole("button", { name: label }));
    await waitFor(async () => {
      const tab = await resolveFocusedTab(store, client);
      expect(tab).toMatchObject({ variant: "resource", resource: { type } });
    });
  });

  describe("newest value", () => {
    const queryNewest = (): Element | null =>
      document.querySelector(".console-channel-overview__newest");

    const createStored = async (): Promise<channel.Channel> =>
      await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT32,
      });

    it("should show for a channel that a plot can draw", async () => {
      await renderOverview((await createStored()).key);
      await findSection("Details");
      expect(queryNewest()).toBeVisible();
    });

    it("should stay out for a channel that opens in a log", async () => {
      await renderOverview((await createChannel()).key);
      await findSection("Details");
      expect(queryNewest()).toBeNull();
    });

    it("should stay out for a user who may not read the data", async () => {
      const as = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0), { type: "panel", key: "" }],
        actions: ["retrieve"],
      });
      await renderOverview((await createStored()).key, { as });
      await findSection("Details");
      expect(queryNewest()).toBeNull();
    });
  });

  it("should leave Open out of its own menu", async () => {
    const ch = await createChannel();
    await renderOverview(ch.key);
    fireEvent.click(await screen.findByRole("button", { name: "More" }));
    await screen.findByText("Copy as JSON");
    expect(screen.queryByText("Open")).toBeNull();
  });

  it("should show the new channel when the tab changes to it", async () => {
    const [a, b] = await Promise.all([
      createVirtualChannel(client),
      createVirtualChannel(client),
    ]);
    const { setTabResource } = await renderOverview(a.key);
    const input = await findName();
    await fill(input, "tank.pressure");
    await screen.findByText(/must hold a visible character/);
    await setTabResource(channel.resourceID(b.key));
    await waitFor(async () => expect((await findName()).value).toBe(b.name));
    expect(screen.queryByText(/must hold a visible character/)).toBeNull();
  });

  it("should say that the channel was deleted", async () => {
    const ch = await createChannel();
    await renderOverview(ch.key);
    await findName();
    await client.channels.delete(ch.key);
    await screen.findByText(`${ch.name} was deleted`);
  });
});
