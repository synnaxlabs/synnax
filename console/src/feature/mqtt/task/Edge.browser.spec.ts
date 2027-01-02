// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt, type Synnax, task } from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createBroker } from "@/feature/mqtt/testutil";
import {
  clickDeploy,
  createChannelReadOnlyClient,
  deployAndAwaitTask,
  expectRowError,
  findChannelListItem,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
} from "@/platform/task/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  findDialogTriggerByText,
  getInputItem,
  getLabeledInput,
  pickOption,
} from "@/testutil";

const client = createTestClient();

await preloadForms(MQTT.Task.FORMS);

// Drafts carry no key; the created task mints its own.
const ZERO_DRAFT: task.New<MQTT.Task.EdgeSchemas> = {
  name: "Sparkplug edge node",
  type: MQTT.Task.EDGE_TYPE,
  config: MQTT.Task.EDGE_SCHEMAS.config.parse({}),
};

const createDraft = async (client: Synnax, config: mqtt.EdgeConfig) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, MQTT.Task.EDGE_SCHEMAS, {
    renameIfTaken: true,
  });

const createTag = (
  key: string,
  overrides: Partial<MQTT.Task.EdgeTag> = {},
): MQTT.Task.EdgeTag => ({ ...mqtt.edgeTagZ.parse({}), key, ...overrides });

const commandChannelOf = ({ command }: MQTT.Task.EdgeTag): number => {
  if (command.type !== "channel") throw new Error(`command is ${command.type}`);
  return command.channel;
};

const middle = (el: HTMLElement): number => {
  const { top, height } = el.getBoundingClientRect();
  return top + height / 2;
};

const createDataChannel = async (dataType: string = "float64") =>
  await client.channels.create({
    name: uniqueName("mqtt_tag"),
    dataType,
    virtual: true,
  });

const retrieveTags = async (key: task.Key) =>
  (await client.tasks.retrieve({ key, schemas: MQTT.Task.EDGE_SCHEMAS })).config.tags;

const createEdgeConfig = (
  device: string,
  tags: MQTT.Task.EdgeTag[],
): mqtt.EdgeConfig => ({
  ...MQTT.Task.EDGE_SCHEMAS.config.parse({}),
  device,
  group: "plant",
  edgeNode: "line1",
  tags,
});

// The form body renders against a configured broker only.
const renderEdge = async (
  tags: MQTT.Task.EdgeTag[] = [],
  options: Omit<RenderTaskFormTabOptions, "onStatuses"> = {},
) => {
  const dev = await createBroker(client);
  const draft = await createDraft(client, createEdgeConfig(dev.key, tags));
  const statuses: Status.NotificationSpec[] = [];
  const result = await renderTaskFormTab(MQTT.Task.FORMS[MQTT.Task.EDGE_TYPE], {
    client,
    taskKey: draft.key,
    onStatuses: (next) => {
      statuses.length = 0;
      statuses.push(...next);
    },
    ...options,
  });
  return { ...result, dev, draft, statuses };
};

const openTagMenu = async (): Promise<void> => {
  fireEvent.contextMenu(await screen.findByLabelText("Tag name"));
};

const addCommandChannel = async (): Promise<void> => {
  await openTagMenu();
  fireEvent.click(await screen.findByText("Add command channel"));
};

describe("MQTT Edge form", () => {
  it("should ask for a broker before it shows the form body", async () => {
    await createBroker(client);
    await renderTaskFormTab(MQTT.Task.FORMS[MQTT.Task.EDGE_TYPE], { task: ZERO_DRAFT });
    await screen.findByText("No device selected");
    expect(screen.queryByText("Tags")).toBeNull();
  });

  it("should show the node fields, the authority, and the empty state", async () => {
    await renderEdge();
    await screen.findByText("No tags in task");
    await screen.findByLabelText(/^Group/);
    expect(screen.getByLabelText(/^Edge node/)).toBeTruthy();
    expect(getLabeledInput("Authority").value).toBe("0");
    within(getInputItem("Authority")).getByText(
      "The control authority of the writes that commands make",
    );
    expect(screen.getByRole("button", { name: "Auto start" })).toBeTruthy();
  });

  it("should add a tag with no channels and the double type", async () => {
    const { draft } = await renderEdge();
    fireEvent.click(await screen.findByText("Add tag"));
    await screen.findByLabelText("Tag name");
    await findDialogTriggerByText("Channel");
    await findDialogTriggerByText("Double");
    expect(screen.getByText("No command channel")).toBeTruthy();
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { name: "", channel: 0, tagType: "double", command: { type: "none" } },
      ]),
    );
  });

  it("should copy the type of the last tag into a new one", async () => {
    const { draft } = await renderEdge([createTag("t1", { tagType: "int16" })]);
    await screen.findByLabelText("Tag name");
    fireEvent.click(screen.getByText("Add tag"));
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { key: "t1" },
        { tagType: "int16" },
      ]),
    );
  });

  it("should keep folders out of the names of tags", async () => {
    const { draft } = await renderEdge([createTag("t1", { name: "oven.temp" })]);
    await openTagMenu();
    await screen.findByText("Add command channel");
    expect(screen.queryByText("Move to folder")).toBeNull();
    fireEvent.click(screen.getByText("Add tag"));
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { name: "oven.temp" },
        { name: "" },
      ]),
    );
  });

  const selectChannel = async (name: string): Promise<void> => {
    fireEvent.click(await findDialogTriggerByText("Channel"));
    await pickOption(name, "Search channels...");
  };

  it("should name an unnamed tag after the channel it picks", async () => {
    const ch = await createDataChannel();
    const { draft } = await renderEdge([createTag("t1")]);
    await selectChannel(ch.name);
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { channel: ch.key, name: ch.name },
      ]),
    );
  });

  it("should keep the name of a named tag when it picks a channel", async () => {
    const ch = await createDataChannel();
    const { draft } = await renderEdge([createTag("t1", { name: "oven/temp" })]);
    await selectChannel(ch.name);
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { channel: ch.key, name: "oven/temp" },
      ]),
    );
  });

  it("should show the channel and the command channel of a tag", async () => {
    const ch = await createDataChannel();
    const cmd = await createDataChannel();
    await renderEdge([
      createTag("t1", {
        channel: ch.key,
        command: { type: "channel", channel: cmd.key },
      }),
    ]);
    await findDialogTriggerByText(ch.name);
    await screen.findByText(cmd.name);
    expect(screen.queryByText("No command channel")).toBeNull();
  });

  it("should show why the channel of a tag could not be read", async () => {
    // The channel select prints the failure of its own read.
    vi.spyOn(console, "error").mockImplementation(() => {});
    const ch = await createDataChannel();
    // The client also reports the failure of its own background reads.
    const failing = createTestClient({ onInternalError: () => {} });
    failRequests(
      failing,
      (target, req) =>
        target === "/channel/retrieve" && JSON.stringify(req).includes('"key"'),
      new Error("the disk is gone"),
    );
    await renderEdge([createTag("t1", { channel: ch.key, name: "pressure" })], {
      client: failing,
    });
    const text = await screen.findByText(
      /channel: Could not read the channel\. The disk is gone\.$/,
    );
    const described = document.querySelector(`[aria-describedby="${text.id}"]`);
    expect(described).not.toBeNull();
  });

  it("should name the command channel of a tag without creating it", async () => {
    const name = uniqueName("zone 1/setpoint");
    const ch = await createDataChannel();
    const { draft } = await renderEdge([createTag("t1", { name, channel: ch.key })]);
    await addCommandChannel();
    const cmdName = `${name.replace(/[ /]/g, "_")}_cmd`;
    await screen.findByText(cmdName);
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { command: { type: "create", name: cmdName } },
      ]),
    );
    expect(await client.channels.retrieve({ name: [cmdName] })).toEqual([]);
  });

  it("should take the commands of a tag from the channel that the user picks", async () => {
    const ch = await createDataChannel();
    const cmd = await newStoredChannel(client);
    const { draft } = await renderEdge([
      createTag("t1", {
        name: "setpoint",
        channel: ch.key,
        command: { type: "create", name: "setpoint_cmd" },
      }),
    ]);
    fireEvent.click(await screen.findByRole("button", { name: "Command channel" }));
    await pickOption(cmd.name, "Search channels...");
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { channel: ch.key, command: { type: "channel", channel: cmd.key } },
      ]),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Command channel" }));
    fireEvent.click(await screen.findByRole("option", { name: /Create channel/ }));
    await waitFor(async () =>
      expect(await retrieveTags(draft.key)).toMatchObject([
        { channel: ch.key, command: { type: "create", name: "setpoint_cmd" } },
      ]),
    );
  });

  it("should mark a new command channel, unless its tag is disabled", async () => {
    const ch = await createDataChannel();
    const on = uniqueName("a_cmd");
    const off = uniqueName("b_cmd");
    await renderEdge([
      createTag("t1", {
        name: "a",
        channel: ch.key,
        command: { type: "create", name: on },
      }),
      createTag("t2", {
        name: "b",
        channel: ch.key,
        command: { type: "create", name: off },
        disabled: true,
      }),
    ]);
    const onItem = await findChannelListItem(on);
    expect(within(onItem).getByRole("img", { name: "New channel" })).toBeTruthy();
    const offItem = await findChannelListItem(off);
    expect(within(offItem).queryByRole("img", { name: "New channel" })).toBeNull();
  });

  it("should refuse a command channel for a tag with no name", async () => {
    const ch = await createDataChannel();
    const { draft, statuses } = await renderEdge([
      createTag("t1", { channel: ch.key }),
    ]);
    await addCommandChannel();
    await waitFor(() =>
      expect(
        statuses.some(({ description }) =>
          description?.includes("Name the tag before adding a command channel"),
        ),
      ).toBe(true),
    );
    const [tag] = await retrieveTags(draft.key);
    expect(tag.command).toEqual({ type: "none" });
  });

  it("should remove the command channel of a tag without deleting it", async () => {
    const ch = await createDataChannel();
    const cmd = await createDataChannel();
    const { draft } = await renderEdge([
      createTag("t1", {
        name: "setpoint",
        channel: ch.key,
        command: { type: "channel", channel: cmd.key },
      }),
    ]);
    await screen.findByText(cmd.name);
    await openTagMenu();
    expect(screen.queryByText("Add command channel")).toBeNull();
    fireEvent.click(await screen.findByText("Remove command channel"));
    await screen.findByText("No command channel");
    await waitFor(async () => {
      const [tag] = await retrieveTags(draft.key);
      expect(tag.command).toEqual({ type: "none" });
    });
    expect((await client.channels.retrieve(cmd.key)).key).toBe(cmd.key);
  });

  it("should rename the command channel through the context menu", async () => {
    const ch = await createDataChannel();
    const cmd = await createDataChannel();
    await renderEdge([
      createTag("t1", {
        name: "setpoint",
        channel: ch.key,
        command: { type: "channel", channel: cmd.key },
      }),
    ]);
    await screen.findByText(cmd.name);
    await openTagMenu();
    fireEvent.click(await screen.findByText("Rename"));
    const editable = await awaitTextEditingElement();
    const renamed = uniqueName("renamed_cmd");
    commitTextEdit(editable, renamed);
    await waitFor(async () =>
      expect((await client.channels.retrieve(cmd.key)).name).toBe(renamed),
    );
  });

  it("should withhold rename from a subject who cannot update channels", async () => {
    const ch = await createDataChannel();
    const cmd = await createDataChannel();
    await renderEdge(
      [
        createTag("t1", {
          name: "setpoint",
          channel: ch.key,
          command: { type: "channel", channel: cmd.key },
        }),
      ],
      { as: await createChannelReadOnlyClient(client) },
    );
    await screen.findByText(cmd.name);
    await openTagMenu();
    // Remove is ungated, so its presence proves the menu resolved before the
    // absence below is read.
    expect(await screen.findByText("Remove")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  describe("deploying against a live Core", () => {
    it("should keep the controls of a tag on the line of its name when it needs one", async () => {
      const ch = await createDataChannel();
      const { container } = await renderEdge([createTag("t1", { channel: ch.key })]);
      const name = await screen.findByLabelText("Tag name");
      const controls = [
        await findDialogTriggerByText(ch.name),
        await findDialogTriggerByText("Double"),
        screen.getByText("No command channel"),
        screen.getByLabelText("Enabled"),
      ];
      const offsets = (): number[] => controls.map((c) => middle(c) - middle(name));
      const before = offsets();
      before.forEach((offset) => expect(Math.abs(offset)).toBeLessThan(1));
      await clickDeploy(container);
      await screen.findByText(/Name is required$/);
      expect(offsets()).toEqual(before);
    });

    it("should put the deploy errors on the fields they belong to", async () => {
      const dev = await createBroker(client);
      const config = { ...createEdgeConfig(dev.key, [createTag("t1")]), group: "a/b" };
      const draft = await createDraft(client, config);
      const { container } = await renderTaskFormTab(
        MQTT.Task.FORMS[MQTT.Task.EDGE_TYPE],
        {
          client,
          taskKey: draft.key,
        },
      );
      await screen.findByLabelText("Tag name");
      await clickDeploy(container);
      await screen.findByText("Group must not hold /, +, or #");
      const select = document.querySelector(".lyra-dialog__trigger[aria-invalid]");
      await expectRowError(select, "Row 1 channel: A channel is required");
      const name = screen.getByLabelText("Tag name");
      const { id } = screen.getByText("Row 1 name: Name is required");
      expect(name.getAttribute("aria-describedby")).toBe(id);
      expect(screen.getByText("(1 more error)")).toBeTruthy();
    });

    it("should keep the config and take the rack of the broker", async () => {
      const ch = await createDataChannel();
      const cmd = await createDataChannel();
      const tag = createTag("t1", {
        name: "setpoint",
        channel: ch.key,
        command: { type: "channel", channel: cmd.key },
        tagType: "float",
      });
      const { container, dev, draft } = await renderEdge([tag]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.EDGE_SCHEMAS,
      );
      expect(created.rack).toBe(dev.rack);
      expect(created.config).toMatchObject({
        device: dev.key,
        group: "plant",
        edgeNode: "line1",
        tags: [tag],
      });
    });

    it("should create the named command channel of a tag, of the type of the tag", async () => {
      const ch = await createDataChannel();
      const cmdName = uniqueName("setpoint_cmd");
      const { container, draft } = await renderEdge([
        createTag("t1", {
          name: "setpoint",
          channel: ch.key,
          tagType: "float",
          command: { type: "create", name: cmdName },
        }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.EDGE_SCHEMAS,
      );
      const cmd = await client.channels.retrieve(
        commandChannelOf(created.config.tags[0]),
      );
      expect(cmd.name).toBe(cmdName);
      expect(cmd.dataType.toString()).toBe("float32");
    });

    it("should create a virtual command channel for a string tag", async () => {
      const ch = await createDataChannel();
      const { container, draft } = await renderEdge([
        createTag("t1", {
          name: "mode",
          channel: ch.key,
          tagType: "string",
          command: { type: "create", name: uniqueName("mode_cmd") },
        }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.EDGE_SCHEMAS,
      );
      const cmd = await client.channels.retrieve(
        commandChannelOf(created.config.tags[0]),
      );
      expect(cmd.virtual).toBe(true);
      expect(cmd.dataType.toString()).toBe("string");
    });

    it("should create no command channel for a disabled tag", async () => {
      const ch = await createDataChannel();
      const disabledName = uniqueName("b_cmd");
      const { container, draft } = await renderEdge([
        createTag("t1", {
          name: "a",
          channel: ch.key,
          command: { type: "create", name: uniqueName("a_cmd") },
        }),
        createTag("t2", {
          name: "b",
          channel: ch.key,
          command: { type: "create", name: disabledName },
          disabled: true,
        }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.EDGE_SCHEMAS,
      );
      expect(created.config.tags[1].command).toEqual({
        type: "create",
        name: disabledName,
      });
      expect(await client.channels.retrieve({ name: [disabledName] })).toEqual([]);
    });

    it("should reuse the command channel of a failed deploy after the form reopens", async () => {
      const ch = await createDataChannel();
      const cmdName = uniqueName("a_cmd");
      const tag = createTag("t1", {
        name: "a",
        channel: ch.key,
        command: { type: "create", name: cmdName },
      });
      const failing = createTag("t2", {
        name: "b",
        channel: ch.key,
        command: { type: "create", name: "bad..name" },
      });
      const first = await renderEdge([tag, failing]);
      await clickDeploy(first.container);
      await waitFor(() =>
        expect(first.statuses.map(({ message }) => message)).toContain(
          "Failed to start task",
        ),
      );
      first.unmount();
      const fixed: MQTT.Task.EdgeTag = {
        ...failing,
        command: { type: "create", name: uniqueName("b_cmd") },
      };
      const config = createEdgeConfig(first.dev.key, [tag, fixed]);
      expect(
        await client.tasks.dispatch(
          first.draft.key,
          task.set({ path: ["config"], value: config }),
        ),
      ).toBe(true);
      const { container } = await renderTaskFormTab(
        MQTT.Task.FORMS[MQTT.Task.EDGE_TYPE],
        {
          client,
          taskKey: first.draft.key,
        },
      );
      const created = await deployAndAwaitTask(
        client,
        container,
        first.draft.key,
        MQTT.Task.EDGE_SCHEMAS,
      );
      const named = await client.channels.retrieve({ name: [cmdName] });
      expect(named.map(({ key }) => key)).toEqual([
        commandChannelOf(created.config.tags[0]),
      ]);
    });
  });
});
