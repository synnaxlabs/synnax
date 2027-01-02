// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  channel,
  DataType,
  type rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { preloadOverview, renderOverview } from "@/feature/channel/overview/testutil";
import { createReadTask, createVirtualChannel } from "@/feature/channel/testutil";
import { createIntegerCopier } from "@/platform/arc/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findButton, isModalDrawn } from "@/platform/modals/testutil";
import { createScale } from "@/platform/scale/testutil";
import { createTaskStatus } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import {
  awaitTextEditingElement,
  findIconButton,
  MONACO_TIMEOUT,
  pickOption,
  queryIcon,
  resolveFocusedTab,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

await preloadOverview();

const ITEMS: Tree.Items = {
  task: Tree.createItem({ typeName: "Task", useOnSelect: () => () => {} }),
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
  });

/** Returns the client of a user who has only these actions on channels and panels. */
const createChannelUser = async (
  ...actions: ("retrieve" | "update")[]
): Promise<Synnax> =>
  await createTestClientWithPolicy(client, {
    name: "test",
    objects: [channel.resourceID(0), { type: "panel", key: "" }],
    actions,
  });

/** Creates a LabJack read that reads the channel at AIN0, with entry in its input. */
const createLabJackRead = async (ch: channel.Channel, entry: object = {}) => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const device = await createLabJack(rack.key);
  const tsk = await rack.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: {
      device: device.key,
      channels: [{ type: "analog", key: "0", channel: ch.key, port: "AIN0", ...entry }],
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

/** Clicks the button with the name once it is enabled. */
const choose = async (name: string): Promise<void> => {
  await userEvent.click(await screen.findByRole("button", { name }));
};

/** @returns a function that lets the next change of the client get its answer. */
const holdAnswer = (as: Synnax): (() => void) => {
  const send = as.channels.dispatch.bind(as.channels);
  const { promise: held, resolve: answer } = Promise.withResolvers<void>();
  vi.spyOn(as.channels, "dispatch").mockImplementationOnce(async (...args) => {
    await send(...args);
    await held;
  });
  return answer;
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
      const { tsk } = await createLabJackRead(ch, { disabled: true });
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

    it("should show the task that writes a video channel", async () => {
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
      });
      const read = await rack.createTask({
        name: uniqueName("video_read"),
        type: "rtsp_read",
        config: { device: camera.key, path: "/main", channel: ch.key },
      });
      await renderOverview(ch.key, { items: ITEMS });
      const entry = await findEntry("Source", read.name);
      await waitFor(() => expect(entry.textContent).toContain(camera.name));
    });

    it("should show the automation that writes a channel with no other writer", async () => {
      const [input, output] = await Promise.all([createChannel(), createChannel()]);
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${input.handle} * 2.0 -> ${output.handle}` },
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

    it(
      "should show the expression of a calculated channel, and no source",
      { timeout: MONACO_TIMEOUT },
      async () => {
        const ch = await createTestCalculatedChannel(client);
        await renderOverview(ch.key, { items: ITEMS });
        const section = await findSection("Calculation");
        await waitFor(() => expect(section.textContent).toContain("return 1"));
        expect(querySection("Source")).toBeNull();
        // Monaco loads to color the text, and slows the input of the next spec.
        await waitFor(
          () =>
            expect(section.querySelector(".console-code-preview span")).not.toBeNull(),
          { timeout: MONACO_TIMEOUT },
        );
      },
    );
  });

  describe("name", () => {
    it("should rename the channel, and its handle with it, when the name loses focus", async () => {
      const ch = await createChannel("Kept");
      await renderOverview(ch.key);
      const input = await findName();
      expect(input.value).toBe(ch.name);
      const name = uniqueName("renamed");
      await fill(input, name);
      await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
      expect(await read(ch.key)).toMatchObject({
        handle: name.toLowerCase(),
        description: "Kept",
      });
      await waitFor(() => expect(input.value).toBe(name));
    });

    it("should show the handle of a channel with no name", async () => {
      const handle = uniqueName("ch");
      const ch = await client.channels.create({
        handle,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await renderOverview(ch.key);
      const input = await findName();
      expect(input.value).toBe(handle);
      await act(async () => fireEvent.focus(input));
      await act(async () => fireEvent.blur(input));
      expect((await read(ch.key)).name).toBe("");
    });

    it("should show the path under the name and copy it", async () => {
      const folder = await createChannelGroup(client);
      const ch = await client.channels.create({
        handle: uniqueName("pt"),
        name: "Chamber pressure, port 1",
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      await renderOverview(ch.key);
      const path = `${folder.handle}.${ch.handle}`;
      const button = await screen.findByRole("button", { name: path });
      const writeText = stubClipboardWriteText();
      fireEvent.click(button);
      await waitFor(() => expect(writeText).toHaveBeenCalledWith(path));
    });

    it("should rename the channel from its tab", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      await findName();
      const text = screen.getByRole("tab").querySelector("[id]");
      assertDefined(text);
      const name = uniqueName("renamed");
      await userEvent.dblClick(text);
      await userEvent.fill(await awaitTextEditingElement(), name);
      await userEvent.keyboard("{Enter}");
      await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
      expect((await read(ch.key)).handle).toBe(name.toLowerCase());
      await waitFor(() => expect(screen.getByRole("tab")).toHaveTextContent(name));
    });

    it("should refuse a name past the cap at its field", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findName();
      const long = "a".repeat(1025);
      await fill(input, long);
      await screen.findByText(/at most 1024 characters/);
      expect(input.value).toBe(long);
      expect((await read(ch.key)).name).toBe(ch.name);
    });

    it("should keep the name when the field is cleared", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      const input = await findName();
      await fill(input, "");
      expect(input.value).toBe(ch.name);
      expect((await read(ch.key)).name).toBe(ch.name);
    });

    it("should save the name of another channel, with a space and a dot", async () => {
      const name = `${uniqueName("Tank")} pressure 0.1`;
      await client.channels.create({
        name,
        handle: uniqueName("ch"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const ch = await createChannel();
      await renderOverview(ch.key);
      await fill(await findName(), name);
      await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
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
        return { ch, calc, name, press };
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
        const { ch, calc, name, press } = await openPlan(rename);
        await press("Rename");
        await waitFor(async () => expect((await read(ch.key)).name).toBe(name));
        await waitFor(() => expect(screen.getByRole("tab")).toHaveTextContent(name));
        expect((await findName()).value).toBe(name);
        const [stored] = await createTestClient().calculations.retrieve({
          output: calc.key,
        });
        expect(stored.expression).toBe(`return ${name} * 2`);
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
      [
        "stored",
        false,
        "float64",
        DataType.FLOAT64,
        `Stored samples keep their data type. ${RUNNING_NOTE}`,
      ],
      ["virtual", true, "Video", DataType.VIDEO, RUNNING_NOTE],
    ])(
      "should say what a new type of a %s channel changes, and save it on confirm",
      async (_, virtual, label, type, note) => {
        const ch = await client.channels.create({
          name: uniqueName("ch"),
          dataType: DataType.FLOAT32,
          virtual,
          description: "Kept",
        });
        await renderOverview(ch.key);
        await findSection("Details");
        await pickType("float32", label);
        await screen.findByText(note);
        expect((await read(ch.key)).dataType.equals(DataType.FLOAT32)).toBe(true);
        await choose("Change data type");
        await waitFor(async () => {
          const stored = await read(ch.key);
          expect(stored.dataType.equals(type)).toBe(true);
          expect(stored.name).toBe(ch.name);
          expect(stored.description).toBe("Kept");
        });
        await waitFor(() => expect(typeTrigger(label)).toBeVisible());
        expect(screen.queryByText(note)).toBeNull();
      },
    );

    it("should list the automations that a new type stops from starting", async () => {
      const { arc: a, input } = await createIntegerCopier();
      await renderOverview(input.key);
      await within(await findSection("Used by")).findByText(a.name);
      await pickType("int16", "float64");
      await screen.findByText(/will not start again until you fix them:$/);
      await within(await findSection("Details")).findByText(a.name);
    });

    it("should keep the data type when the change is cancelled", async () => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      await findSection("Details");
      await pickType("float32", "float64");
      fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(typeTrigger("float32")).toBeVisible());
      expect((await read(ch.key)).dataType.equals(DataType.FLOAT32)).toBe(true);
    });

    it("should keep a type picked while the last change saves", async () => {
      const ch = await createChannel();
      const as = createTestClient();
      const answer = holdAnswer(as);
      await renderOverview(ch.key, { as });
      await findSection("Details");
      await pickType("float32", "float64");
      await choose("Change data type");
      await waitFor(() => expect(typeTrigger("float64")).toBeVisible());
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Change data type" })).toBeNull(),
      );
      await pickType("float64", "String");
      const button = await screen.findByRole("button", { name: "Change data type" });
      expect(button).toHaveAttribute("aria-disabled", "true");
      answer();
      await waitFor(() => expect(button).toBeEnabled());
      fireEvent.click(button);
      await waitFor(async () =>
        expect((await read(ch.key)).dataType.equals(DataType.STRING)).toBe(true),
      );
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
      await waitFor(() => expect(change).toBeEnabled());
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

    it("should lock the data type of a calculated channel and say why", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderOverview(ch.key);
      await screen.findByText("The calculation sets the data type");
      expect(typeTrigger("int64")).toHaveAttribute("aria-disabled", "true");
    });

    it("should lock the data type of a calculated channel whose calculation the user cannot read", async () => {
      const { key } = await createTestCalculatedChannel(client);
      const as = await createChannelUser("retrieve", "update");
      expect((await as.channels.retrieve(key)).payload.calculation).toBeUndefined();
      await renderOverview(key, { as });
      await screen.findByText("The calculation sets the data type");
      expect(typeTrigger("int64")).toHaveAttribute("aria-disabled", "true");
      expect(querySection("Calculation")).toBeNull();
    });
  });

  describe("unit", () => {
    // The keys of psi and V as the first unit of a channel.
    const PSI = 7483;
    const V = 13445;
    // The keys of bar, V, and no unit after a first one.
    const LATER_BAR = 55294;
    const LATER_V = 55973;
    const LATER_NONE = 41535;

    const createWithUnit = async (
      props: Partial<channel.New> = {},
    ): Promise<channel.Channel> =>
      await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT32,
        virtual: true,
        ...props,
      });

    const findUnit = async (): Promise<HTMLInputElement> =>
      await screen.findByRole<HTMLInputElement>("textbox", { name: "Unit" });

    const queryUnit = (): HTMLElement | null =>
      screen.queryByRole("textbox", { name: "Unit" });

    const pick = async (label: string): Promise<void> => {
      await userEvent.click(await screen.findByText(label));
    };

    it.each<
      [
        string,
        { unit?: string; virtual: boolean },
        string,
        string | null,
        string,
        string,
        object,
      ]
    >([
      [
        "the first unit of a virtual channel",
        { virtual: true },
        "PSI",
        null,
        "psi: Pounds per square inch. The numbers stay the same.",
        "Set unit",
        { unit: "psi", units: { 0: "psi" } },
      ],
      [
        "a first unit for every sample",
        { virtual: false },
        "psi",
        null,
        "psi: Pounds per square inch. The stored samples are in psi too. The numbers stay the same.",
        "Set unit",
        { unit: "psi", units: { 0: "psi" } },
      ],
      [
        "a first unit for new samples only",
        { virtual: false },
        "psi",
        "New samples are in psi",
        "psi: Pounds per square inch. The stored samples stay as they are.",
        "Set unit",
        { unit: "psi", units: { [PSI]: "psi" } },
      ],
      [
        "another unit for new samples",
        { unit: "psi", virtual: false },
        "bar",
        null,
        "Stored samples stay in psi. Automations, calculations, and screens keep their numbers.",
        "Change unit",
        { unit: "bar", units: { 0: "psi", [LATER_BAR]: "bar" } },
      ],
      [
        "a unit that the old one does not convert to",
        { unit: "psi", virtual: true },
        "v",
        null,
        "V: Volts. Synnax cannot convert V to psi.",
        "Change unit",
        { unit: "V", units: { 0: "psi", [LATER_V]: "V" } },
      ],
      [
        "no unit for new samples",
        { unit: "psi", virtual: false },
        "",
        null,
        "Stored samples stay in psi. Automations, calculations, and screens keep their numbers.",
        "Remove unit",
        { unit: "", units: { 0: "psi", [LATER_NONE]: "" } },
      ],
      [
        "a correction",
        { unit: "psi", virtual: false },
        "bar",
        "It was always bar",
        "This corrects a wrong unit. Samples in psi become bar, and their numbers stay the same.",
        "Correct unit",
        { unit: "bar", units: { 0: "bar" } },
      ],
      [
        "no unit in place of a wrong one",
        { unit: "psi", virtual: false },
        "",
        "It never had a unit",
        "This corrects a wrong unit. Samples in psi will have no unit, and their numbers stay the same.",
        "Remove unit",
        { unit: "", units: { 0: "" } },
      ],
    ])(
      "should save %s on confirm",
      async (_, props, text, choice, note, button, expected) => {
        const ch = await createWithUnit(props);
        await renderOverview(ch.key);
        await fill(await findUnit(), text);
        if (choice != null) await pick(choice);
        await screen.findByText(note);
        expect((await read(ch.key)).unit).toEqual(ch.unit);
        await choose(button);
        await waitFor(async () => {
          const { unit, units } = await read(ch.key);
          expect({ unit, units }).toEqual(expected);
        });
        await waitFor(() => expect(screen.queryByText(note)).toBeNull());
        expect(await findUnit()).toHaveValue((await read(ch.key)).unit);
      },
    );

    it("should correct every sample in the unit, the labeled old ones too", async () => {
      const ch = await createWithUnit();
      await client.channels.dispatch(ch.key, [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" }),
      ]);
      await renderOverview(ch.key);
      await fill(await findUnit(), "bar");
      await pick("It was always bar");
      await choose("Correct unit");
      await waitFor(async () =>
        expect((await read(ch.key)).units).toEqual({ 0: "bar", [PSI]: "bar" }),
      );
    });

    /** Creates an automation that compares the channel with 50psi. */
    const createReader = async (ch: channel.Channel): Promise<arc.Arc> => {
      const high = await client.channels.create({
        name: uniqueName("high"),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const a = await client.arcs.create({
        name: uniqueName("arc"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${ch.handle} > 50psi -> ${high.handle}` },
        },
      });
      // The Core stores the channels of an automation a moment after the create.
      await expect
        .poll(async () => (await client.arcs.retrieve(a.key)).reads)
        .toEqual([ch.key]);
      return a;
    };

    // The "Used by" section can name the same automation, so these look only beside the
    // unit.
    const findInDetails = async (text: string | RegExp): Promise<HTMLElement> =>
      await within(await findSection("Details")).findByText(text);
    const queryInDetails = async (text: string): Promise<HTMLElement | null> =>
      within(await findSection("Details")).queryByText(text);

    it("should name the scale that sets the unit, and open it", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const s = await createScale(client);
      await createLabJackRead(ch, { scale: s.key });
      const { store } = await renderOverview(ch.key);
      await findInDetails("Set by");
      await findInDetails("psi");
      expect(queryUnit()).toBeNull();
      const link = await findIconButton(await findSection("Details"), "scale");
      expect(link).toHaveTextContent(s.name);
      fireEvent.click(link);
      await waitFor(async () => {
        const tab = await resolveFocusedTab(store, client);
        expect(tab).toMatchObject({ variant: "view", type: "library" });
      });
    });

    it("should name the task whose input sets the unit, and open it", async () => {
      const ch = await createWithUnit({ unit: "V" });
      const { tsk } = await createLabJackRead(ch);
      const { store } = await renderOverview(ch.key);
      await findInDetails("Set by");
      await findInDetails("V");
      expect(queryUnit()).toBeNull();
      const link = await findIconButton(await findSection("Details"), "logo-labjack");
      expect(link).toHaveTextContent(tsk.name);
      fireEvent.click(link);
      await waitFor(async () => {
        const tab = await resolveFocusedTab(store, client);
        expect(tab).toMatchObject({
          variant: "resource",
          resource: task.resourceID(tsk.key),
        });
      });
    });

    it("should say which unit the next deploy sets", async () => {
      const ch = await createWithUnit({ unit: "V" });
      const s = await createScale(client);
      const { tsk } = await createLabJackRead(ch);
      await renderOverview(ch.key);
      await findInDetails("Set by");
      const path = ["config", "channels", "0", "scale"];
      await client.tasks.dispatch(tsk.key, task.set({ path, value: s.key }));
      await findInDetails("The next deploy sets psi, from");
      await findInDetails(s.name);
      await findInDetails("V");
    });

    it("should let a person edit the unit that a disabled input stated", async () => {
      const ch = await createWithUnit({ unit: "V" });
      const { tsk } = await createLabJackRead(ch);
      await renderOverview(ch.key);
      await findInDetails("Set by");
      const path = ["config", "channels", "0", "disabled"];
      await client.tasks.dispatch(tsk.key, task.set({ path, value: true }));
      expect(await findUnit()).toHaveValue("V");
      expect(await queryInDetails("Set by")).toBeNull();
    });

    it("should name the task that sets the unit when others skip it", async () => {
      const ch = await createWithUnit({ unit: "V" });
      await createLabJackRead(ch, { disabled: true });
      const { tsk } = await createLabJackRead(ch);
      await createLabJackRead(ch, { disabled: true });
      await renderOverview(ch.key);
      await findInDetails("Set by");
      await findInDetails(tsk.name);
      expect(queryUnit()).toBeNull();
    });

    it("should name what sets the unit behind a task that states none", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const s = await createScale(client);
      // The Core lists a LabJack task before a Modbus one.
      await createLabJackRead(ch, { type: "digital", port: "DIO4" });
      const entry = { type: "holding_register", address: 1, scale: s.key };
      await createReadTask(client, [ch.key], entry);
      await renderOverview(ch.key);
      await findInDetails("Set by");
      await findInDetails(s.name);
      expect(queryUnit()).toBeNull();
    });

    it("should let a person edit a unit that the task does not state", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const tsk = await createReadTask(client, [ch.key]);
      await renderOverview(ch.key);
      await within(await findSection("Source")).findByText(tsk.name);
      expect(await findUnit()).toBeEnabled();
      expect(await queryInDetails("Set by")).toBeNull();
    });

    it("should list the automations that a correction changes", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const a = await createReader(ch);
      await renderOverview(ch.key);
      await fill(await findUnit(), "bar");
      await screen.findByText(/^Automations, calculations, and screens keep/);
      expect(await queryInDetails(a.name)).toBeNull();
      await pick("It was always bar");
      await screen.findByText(/These automations, calculations, and tasks change:$/);
      // The "Used by" section names the automation too.
      await within(await findSection("Details")).findByText(a.name);
      await screen.findByText("Line 1: 50psi is 3.44738 bar");
    });

    it("should list the automations that skip samples in the new unit", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const a = await createReader(ch);
      await renderOverview(ch.key);
      await fill(await findUnit(), "V");
      await screen.findByText(
        /These automations, calculations, and tasks need attention:$/,
      );
      await findInDetails(a.name);
      await screen.findByText("skips each new sample, since V does not convert to psi");
    });

    it.each(["New samples are in V", "It was always V"])(
      "should list the automations that skip samples after a stretch with no unit: %s",
      async (label) => {
        const ch = await createWithUnit({ unit: "psi", virtual: false });
        await createReader(ch);
        await client.channels.dispatch(ch.key, [channel.setUnit({ unit: "" })]);
        await renderOverview(ch.key);
        await fill(await findUnit(), "V");
        await pick(label);
        await screen.findByText(
          "skips each new sample, since V does not convert to psi",
        );
      },
    );

    it("should list an automation from after the unit was last typed", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      await createReader(ch);
      await renderOverview(ch.key);
      await fill(await findUnit(), "bar");
      await pick("It was always bar");
      await screen.findByText("Line 1: 50psi is 3.44738 bar");
      await choose("Cancel");
      await createReader(ch);
      await fill(await findUnit(), "bar");
      await pick("It was always bar");
      await waitFor(() =>
        expect(screen.getAllByText("Line 1: 50psi is 3.44738 bar")).toHaveLength(2),
      );
    });

    it("should count the automations that the user cannot open", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const a = await createReader(ch);
      const as = await createChannelUser("retrieve", "update");
      await renderOverview(ch.key, { as });
      await fill(await findUnit(), "bar");
      await pick("It was always bar");
      await screen.findByText("1 that you cannot open");
      expect(await queryInDetails(a.name)).toBeNull();
    });

    it("should say that it did not find the automations, and still save", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      const as = createTestClient();
      vi.spyOn(as.arcs, "retrieveAffectedPrograms").mockRejectedValue(
        new Error("no answer"),
      );
      await renderOverview(ch.key, { as });
      await fill(await findUnit(), "bar");
      await screen.findByText(
        /could not find the automations, calculations, and tasks/,
      );
      await choose("Change unit");
      await waitFor(async () => expect((await read(ch.key)).unit).toEqual("bar"));
    });

    it("should list the output that does not take a first unit", async () => {
      const ch = await createWithUnit();
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const { key: device } = await createLabJack(rack.key);
      const output = await rack.createTask({
        name: uniqueName("write"),
        type: "labjack_write",
        config: {
          device,
          channels: [{ key: "a", type: "analog", port: "DAC0", cmdChannel: ch.key }],
        },
      });
      await renderOverview(ch.key);
      await fill(await findUnit(), "psi");
      await findInDetails(output.name);
      await findInDetails(
        "takes commands in V, so its channel needs a unit that converts to V",
      );
      await screen.findByText(/Synnax refuses this change because of what is in red:$/);
      expect(await screen.findByRole("button", { name: "Set unit" })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      await fill(await findUnit(), "mV");
      await findInDetails("converts each command from mV to V");
      await choose("Set unit");
      await waitFor(async () => expect((await read(ch.key)).unit).toEqual("mV"));
    });

    it("should only correct a unit that the results of a calculation do not convert to", async () => {
      const { name } = await createWithUnit({ unit: "psi" });
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${name} * 2`,
      });
      await client.channels.dispatch(output, channel.setUnit({ unit: "psi" }));
      await renderOverview(output);
      await fill(await findUnit(), "V");
      await findInDetails(/gives its results in psi, which does not convert to V/);
      expect(screen.getByRole("button", { name: "Change unit" })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      await pick("It was always V");
      await choose("Correct unit");
      await waitFor(async () => expect((await read(output)).unit).toEqual("V"));
    });

    it("should leave samples in another unit out of a first unit", async () => {
      const ch = await createWithUnit({ virtual: false });
      await client.channels.dispatch(ch.key, [
        channel.setUnit({ unit: "V" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" }),
        channel.labelUnit({ key: V, unit: "" }),
      ]);
      await renderOverview(ch.key);
      await fill(await findUnit(), "bar");
      await screen.findByText(
        "The stored samples with no unit are in bar too. The numbers stay the same.",
      );
      await choose("Set unit");
      await waitFor(async () =>
        expect((await read(ch.key)).units).toEqual({ 0: "psi", [V]: "bar" }),
      );
    });

    it("should take a unit that Synnax does not know, and say so", async () => {
      const ch = await createWithUnit();
      await renderOverview(ch.key);
      await fill(await findUnit(), "widgets");
      await screen.findByText(/Synnax does not know this unit/);
      await choose("Set unit");
      await waitFor(async () => expect((await read(ch.key)).unit).toEqual("widgets"));
    });

    it("should hide the unit while the channel holds text, and keep it", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      await renderOverview(ch.key);
      await findSection("Details");
      await findUnit();
      await pickType("float32", "String");
      await screen.findByText(RUNNING_NOTE);
      await choose("Change data type");
      await waitFor(() =>
        expect(screen.queryByRole("textbox", { name: "Unit" })).toBeNull(),
      );
      await pickType("String", "float64");
      await choose("Change data type");
      expect(await findUnit()).toHaveValue("psi");
    });

    it("should keep the unit when the change is cancelled", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      await renderOverview(ch.key);
      await fill(await findUnit(), "bar");
      await choose("Cancel");
      await waitFor(async () => expect(await findUnit()).toHaveValue("psi"));
      expect((await read(ch.key)).unit).toEqual("psi");
    });

    it("should ask nothing more once the channel has the unit", async () => {
      const ch = await createWithUnit();
      const as = createTestClient();
      const answer = holdAnswer(as);
      await renderOverview(ch.key, { as });
      await fill(await findUnit(), "psi");
      await choose("Set unit");
      await waitFor(() =>
        expect(screen.queryByText(/numbers stay the same/)).toBeNull(),
      );
      expect(await findUnit()).toHaveValue("psi");
      answer();
    });

    it("should keep a unit typed while the last change saves", async () => {
      const ch = await createWithUnit();
      const as = createTestClient();
      const answer = holdAnswer(as);
      await renderOverview(ch.key, { as });
      await fill(await findUnit(), "psi");
      await choose("Set unit");
      await waitFor(() =>
        expect(screen.queryByText(/numbers stay the same/)).toBeNull(),
      );
      await fill(await findUnit(), "bar");
      const button = await screen.findByRole("button", { name: "Change unit" });
      expect(button).toHaveAttribute("aria-disabled", "true");
      answer();
      await waitFor(() => expect(button).toBeEnabled());
      await choose("Change unit");
      await waitFor(async () => expect((await read(ch.key)).unit).toEqual("bar"));
    });

    it("should keep the typed unit when the change fails", async () => {
      const ch = await createWithUnit();
      const as = createTestClient();
      const dispatch = vi
        .spyOn(as.channels, "dispatch")
        .mockRejectedValueOnce(new Error("no answer"));
      await renderOverview(ch.key, { as });
      await fill(await findUnit(), "psi");
      await choose("Set unit");
      await waitFor(() => expect(dispatch).toHaveBeenCalledOnce());
      const button = await screen.findByRole("button", { name: "Set unit" });
      await waitFor(() => expect(button).toBeEnabled());
      expect(await findUnit()).toHaveValue("psi");
      await choose("Set unit");
      await waitFor(async () => expect((await read(ch.key)).unit).toEqual("psi"));
    });

    it("should ask nothing for another way to write the same unit", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      await renderOverview(ch.key);
      await fill(await findUnit(), "PSI ");
      await waitFor(async () => expect(await findUnit()).toHaveValue("psi"));
      expect(screen.queryByRole("button", { name: "Correct unit" })).toBeNull();
    });

    it.each([
      ["text", DataType.STRING],
      ["true and false", DataType.BOOLEAN],
      ["times", DataType.TIMESTAMP],
    ])("should have no unit for a channel of %s", async (_, dataType) => {
      const ch = await createWithUnit({ dataType });
      await renderOverview(ch.key);
      await findSection("Details");
      expect(queryUnit()).toBeNull();
    });

    it("should show the unit to a user who may not edit it", async () => {
      const ch = await createWithUnit({ unit: "psi" });
      await renderOverview(ch.key, { as: await createChannelUser("retrieve") });
      await findInDetails("psi");
      expect(queryUnit()).toBeNull();
    });

    it("should show no empty field to a user who may not edit it", async () => {
      const ch = await createWithUnit();
      await renderOverview(ch.key, { as: await createChannelUser("retrieve") });
      await findSection("Details");
      expect(queryUnit()).toBeNull();
    });
  });

  describe("folder", () => {
    it("should name the project of a channel in no folder", async () => {
      const { project, setTabResource } = await renderOverview(
        (await createChannel()).key,
      );
      const ch = await client.channels.create({
        name: uniqueName("held"),
        dataType: DataType.FLOAT32,
        virtual: true,
        project,
      });
      await setTabResource(channel.resourceID(ch.key));
      const { name } = await client.projects.retrieve(project);
      expect(await screen.findByText(name)).toBeVisible();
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
      await pickOption(folder.name, "Search folders...");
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
      fireEvent.doubleClick(
        within(screen.getByRole("tab")).getByText(channel.displayName(ch)),
      );
      expect(document.querySelector('[contenteditable="true"]')).toBeNull();
    };

    it("should be read only for a built-in channel", async () => {
      await renderOverview((await client.channels.retrieve("sy_task_cmd")).key);
      await expectReadOnly(await client.channels.retrieve("sy_task_cmd"));
    });

    it("should be read only for a user who may not update channels", async () => {
      const ch = await createChannel("Inlet pressure");
      const as = await createChannelUser("retrieve");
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

    it.each([
      ["show for a channel that a plot can draw", false, undefined, true],
      ["stay out for a channel that opens in a log", true, undefined, false],
      ["stay out for a user who may not read the data", false, "retrieve", false],
    ] as const)("should %s", async (_, virtual, action, shown) => {
      const ch = await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT32,
        virtual,
      });
      const as = action == null ? undefined : await createChannelUser(action);
      await renderOverview(ch.key, { as });
      await findSection("Details");
      if (shown) expect(queryNewest()).toBeVisible();
      else expect(queryNewest()).toBeNull();
    });
  });

  it("should leave Open out of its own menu", async () => {
    const ch = await createChannel();
    await renderOverview(ch.key);
    fireEvent.click(await screen.findByRole("button", { name: "More" }));
    const menu = await screen.findByRole("dialog", { name: "Channel actions" });
    await within(menu).findByText("Copy");
    expect(screen.queryByText("Open")).toBeNull();
  });

  it.each(["the button", "a right click"])(
    "should select the name for Rename from %s",
    async (from) => {
      const ch = await createChannel();
      await renderOverview(ch.key);
      if (from === "the button")
        fireEvent.click(await screen.findByRole("button", { name: "More" }));
      else fireEvent.contextMenu(await findSection("Details"));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
      await waitFor(() => expect(screen.queryByRole("menuitem")).toBeNull());
      const input = screen.getByRole<HTMLInputElement>("textbox", { name: "Name" });
      expect(input).toHaveFocus();
      expect(input.selectionStart).toBe(0);
      expect(input.selectionEnd).toBe(ch.name.length);
    },
  );

  it("should open the channel menu on a right click on the page", async () => {
    const ch = await createChannel();
    await renderOverview(ch.key);
    fireEvent.contextMenu(await findSection("Details"));
    await screen.findByRole("menuitem", { name: "Copy" });
    expect(screen.queryByRole("menuitem", { name: "Open" })).toBeNull();
  });

  it("should not act on the channel from a right click on another record", async () => {
    const [ch, output] = await Promise.all([createChannel(), createChannel()]);
    const { tsk } = await createLabJackRead(ch);
    const program = await client.arcs.create({
      name: uniqueName("program"),
      type: "automation",
      source: { mode: "text", text: { raw: `${ch.handle} * 2.0 -> ${output.handle}` } },
    });
    await renderOverview(ch.key, { items: ITEMS });
    const entry = await findEntry("Source", tsk.name);
    const use = await within(await findSection("Used by")).findByText(program.name);
    const details = await findSection("Details");
    for (const record of [entry, use]) {
      // The menu of the channel shows first, so the next one does not wait for a read.
      fireEvent.contextMenu(details);
      await screen.findByRole("menuitem", { name: "Copy" });
      fireEvent.contextMenu(record);
      await waitFor(() =>
        expect(screen.getAllByRole("menuitem").map((el) => el.textContent)).toEqual([
          "Reload Console",
        ]),
      );
    }
  });

  it("should show the new channel when the tab changes to it", async () => {
    const refusal = "Name must be at most 1024 characters long";
    const [a, b] = await Promise.all([
      createVirtualChannel(client),
      createVirtualChannel(client),
    ]);
    const { setTabResource } = await renderOverview(a.key);
    const input = await findName();
    await fill(input, "a".repeat(1025));
    await screen.findByText(refusal);
    await setTabResource(channel.resourceID(b.key));
    await waitFor(async () => expect((await findName()).value).toBe(b.name));
    expect(screen.queryByText(refusal)).toBeNull();
  });

  it("should say that the channel was deleted", async () => {
    const ch = await createChannel();
    await renderOverview(ch.key);
    await findName();
    await client.channels.delete(ch.key);
    await screen.findByText(`${ch.name} was deleted`);
  });
});
