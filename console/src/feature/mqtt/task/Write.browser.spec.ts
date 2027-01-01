// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, icd, mqtt, type Synnax, type task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createBroker, openScanner } from "@/feature/mqtt/testutil";
import { handleOf } from "@/platform/channel/testutil";
import { ICD } from "@/platform/icd";
import {
  createICDReaderClient,
  createTextFormat,
  focusedIn,
  isDimmed,
  moveToFolder,
  pickMessage,
  pickMessageFormat,
  removeField,
  retrieveNames,
  retype,
  selectedIn,
  setField,
  titleOf,
} from "@/platform/icd/testutil";
import {
  clickDeploy,
  clickFailedDeploy,
  clickListButton,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findDetailsButton,
  findDetailsPane,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { getSwitchInput } from "@/testutil";

const client = createTestClient();

await preloadForms(MQTT.Task.FORMS);

// Drafts carry no key; the created task mints its own.
const ZERO_DRAFT: task.New<MQTT.Task.WriteSchemas> = {
  name: "MQTT write task",
  type: MQTT.Task.WRITE_TYPE,
  config: MQTT.Task.WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (client: Synnax, config: mqtt.WriteConfig) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, MQTT.Task.WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

/**
 * Creates an ICD that holds one message with a float field at /value, and a plain
 * target that sends the commands of a new channel to it.
 */
const createPlainTarget = async (
  key: string,
  topic: string,
  overrides: Partial<MQTT.Task.PlainWriteTarget> = {},
): Promise<MQTT.Task.PlainWriteTarget> => {
  const message = icd.messageZ.parse({
    name: "Command",
    payload: {
      format: "json",
      fields: [{ name: "value", pointer: "/value", type: "float" }],
    },
  });
  const [ic, cmd] = await Promise.all([
    client.icds.create({ name: uniqueName("format"), messages: [message] }),
    client.channels.create({
      name: uniqueName("mqtt_cmd"),
      dataType: "float64",
      virtual: true,
    }),
  ]);
  if (message.payload.format !== "json") throw new Error("expected a JSON message");
  const [field] = message.payload.fields;
  return {
    ...mqtt.plainWriteTargetZ.parse({
      type: "plain",
      icd: ic.key,
      message: {
        message: message.key,
        bindings: [{ type: "channel", field: field.key, channel: cmd.key }],
      },
    }),
    key,
    topic,
    ...overrides,
  };
};

const createTagTarget = (
  key: string,
  tag: string,
  overrides: Partial<MQTT.Task.SparkplugWriteTarget> = {},
): MQTT.Task.SparkplugWriteTarget => ({
  ...mqtt.sparkplugWriteTargetZ.parse({ type: "sparkplug" }),
  key,
  group: "plant",
  edgeNode: "line1",
  tag,
  ...overrides,
});

const retrieveTargets = async (key: task.Key) =>
  (await client.tasks.retrieve({ key, schemas: MQTT.Task.WRITE_SCHEMAS })).config
    .targets;

const createWriteConfig = (
  device: string,
  targets: MQTT.Task.WriteTarget[],
): mqtt.WriteConfig => ({
  ...MQTT.Task.WRITE_SCHEMAS.config.parse({}),
  device,
  targets,
});

interface RenderWriteOptions extends RenderTaskFormTabOptions {
  /** The broker of the task. Absent creates one. */
  dev?: mqtt.broker.Broker;
}

// The form body renders against a configured broker only.
const renderWrite = async (
  targets: MQTT.Task.WriteTarget[] = [],
  { dev: given, ...options }: RenderWriteOptions = {},
) => {
  const dev = given ?? (await createBroker(client));
  const draft = await createDraft(client, createWriteConfig(dev.key, targets));
  const result = await renderTaskFormTab(MQTT.Task.FORMS[MQTT.Task.WRITE_TYPE], {
    client,
    taskKey: draft.key,
    ...options,
  });
  return { ...result, dev, draft };
};

/** Creates an ICD that holds one JSON message of the fields, with unique names. */
const createFormat = async (fields: icd.JSONField[]) => {
  const message = icd.messageZ.parse({
    name: uniqueName("command"),
    payload: { format: "json", fields },
  });
  const ic = await client.icds.create({
    name: uniqueName("valve"),
    messages: [message],
  });
  return { ic, message };
};

const createField = (
  name: string,
  type: icd.JSONField["type"],
  rest: Partial<icd.JSONField> = {},
): icd.JSONField => icd.jsonFieldZ.parse({ name, pointer: `/${name}`, type, ...rest });

/** @returns the channel of each channel binding of a plain target. */
const boundChannels = (target: MQTT.Task.WriteTarget): channel.Key[] =>
  target.type === "plain"
    ? target.message.bindings.flatMap((b) => (b.type === "channel" ? [b.channel] : []))
    : [];

/** Creates a plain target that sends a message of the fields, with no channels. */
const createFormatTarget = async (fields: icd.JSONField[]) => {
  const { ic, message } = await createFormat(fields);
  const target = mqtt.plainWriteTargetZ.parse({
    type: "plain",
    key: "t1",
    topic: "plant/valve/set",
    icd: ic.key,
    message: ICD.Write.create(message),
  });
  return { ic, message, target };
};

// The add button renders once the form leaves its loading preview.
const openAddTargets = async () => {
  await clickListButton("Add targets");
  return within(await screen.findByRole("dialog"));
};

/** Opens the prompt of Add a topic by name. @returns its Topic input. */
const promptTopic = async (): Promise<HTMLElement> => {
  const dialog = await openAddTargets();
  fireEvent.click(await dialog.findByRole("button", { name: "Add a topic by name" }));
  return await screen.findByPlaceholderText("Topic");
};

const addTopic = async (topic = "plant/kiln/set"): Promise<void> => {
  fireEvent.change(await promptTopic(), { target: { value: topic } });
  fireEvent.click(screen.getByRole("button", { name: "Add" }));
  await screen.findByText("Publish");
};

const setTopic = async (topic: string): Promise<void> => {
  const input = await screen.findByLabelText(/^Topic( \*)?$/);
  fireEvent.change(input, { target: { value: topic } });
  fireEvent.blur(input);
};

/** @returns the plain targets of the task, once it has one. */
const waitForPlain = async (key: task.Key): Promise<MQTT.Task.PlainWriteTarget[]> => {
  let plain: MQTT.Task.PlainWriteTarget[] = [];
  await waitFor(async () => {
    plain = (await retrieveTargets(key)).filter((t) => t.type === "plain");
    expect(plain).toHaveLength(1);
  });
  return plain;
};

/** @returns the name of the message of the first plain target of the task. */
const messageNameOf = async (key: task.Key): Promise<string | undefined> => {
  const [target] = await waitForPlain(key);
  const [ic] = await client.icds.retrieve([target.icd]);
  return ic.messages.find((m) => m.key === target.message.message)?.name;
};

const addTag = async (): Promise<void> => {
  const dialog = await openAddTargets();
  fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
  fireEvent.click(await dialog.findByRole("button", { name: "Add a tag by name" }));
  await screen.findByText("Edge node");
};

describe("MQTT Write form", () => {
  // This first test pays the one-time load of the lazy form, which takes over 10 s on
  // a loaded CI runner.
  it("should show the empty state and add + select a target", async () => {
    await renderWrite();
    await screen.findByText("No target selected");
    await addTag();
    expect(screen.getByText("Sparkplug B type")).toBeTruthy();
  }, 30_000);

  it("should open Add targets from the empty details pane", async () => {
    await renderWrite();
    fireEvent.click(await findDetailsButton("Add targets"));
    await screen.findByRole("dialog");
  });

  it("should offer no add in the empty details pane of a preview", async () => {
    await renderWrite([], { as: await createTestClientWithRole(client, "Viewer") });
    const details = await findDetailsPane();
    await within(details).findByText("No target selected");
    expect(within(details).queryByRole("button", { name: "Add targets" })).toBeNull();
  });

  it("should show the topic settings of a plain target", async () => {
    await renderWrite([
      await createPlainTarget("t1", "plant/valve/set", { retained: true }),
    ]);
    await screen.findByText("Publish");
    expect(screen.getByDisplayValue("plant/valve/set")).toBeTruthy();
    expect(screen.getByText("At least once (1)")).toBeTruthy();
    expect(getSwitchInput("Retain").checked).toBe(true);
    expect(screen.queryByText("JSON type")).toBeNull();
  });

  it("should focus the tree on a new target", async () => {
    await renderWrite();
    await addTopic();
    const item = await screen.findByRole("treeitem", { name: /plant\/kiln\/set/ });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("tree")));
    expect(item.getAttribute("aria-selected")).toBe("true");
  });

  it("should duplicate a plain target with its message and bindings, but no command channels", async () => {
    const plain = await createPlainTarget("t1", "plant/valve/set");
    const [binding] = plain.message.bindings;
    const { draft } = await renderWrite([plain]);
    fireEvent.contextMenu(
      await screen.findByRole("treeitem", { name: /plant\/valve/ }),
    );
    fireEvent.click(await screen.findByText("Duplicate"));
    await waitFor(async () => {
      const targets = await retrieveTargets(draft.key);
      expect(targets).toMatchObject([
        { key: "t1", message: plain.message },
        {
          topic: plain.topic,
          icd: plain.icd,
          message: { ...plain.message, bindings: [{ ...binding, channel: 0 }] },
        },
      ]);
      expect(targets[1].key).not.toBe("t1");
    });
  });

  it("should mark a new command channel, unless its target is disabled", async () => {
    await renderWrite([
      createTagTarget("s1", "setpoint"),
      createTagTarget("s2", "spare", { disabled: true }),
    ]);
    const on = await screen.findByRole("treeitem", { name: /setpoint/ });
    expect(within(on).getByRole("img", { name: "New channel" })).toBeTruthy();
    const off = screen.getByRole("treeitem", { name: /spare/ });
    expect(within(off).queryByRole("img", { name: "New channel" })).toBeNull();
  });

  it("should mark a field that deploying puts on a new channel, but not one that sends its default", async () => {
    const setpoint = createField("setpoint", "float");
    const mode = createField("mode", "string", { default: "auto" });
    const { target } = await createFormatTarget([setpoint, mode]);
    await renderWrite([target]);
    const on = await screen.findByRole("treeitem", { name: /^setpoint/ });
    expect(within(on).getByRole("img", { name: "New channel" })).toBeTruthy();
    const off = screen.getByRole("treeitem", { name: /^mode/ });
    expect(within(off).queryByRole("img", { name: "New channel" })).toBeNull();
  });

  it("should keep the command channels of a deployed target when its topic changes", async () => {
    const setpoint = createField("setpoint", "float");
    const { target } = await createFormatTarget([setpoint]);
    const first = await renderWrite([target]);
    const deployed = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      MQTT.Task.WRITE_SCHEMAS,
    );
    const [stored] = boundChannels(deployed.config.targets[0]);
    expect(stored).not.toBe(0);
    first.unmount();
    const { container } = await renderTaskFormTab(
      MQTT.Task.FORMS[MQTT.Task.WRITE_TYPE],
      { client, taskKey: first.draft.key },
    );
    fireEvent.click(await screen.findByRole("treeitem", { name: /plant\/valve\/set/ }));
    fireEvent.change(await screen.findByDisplayValue("plant/valve/set"), {
      target: { value: "plant/valve/speed" },
    });
    const moved = await deployAndAwaitTask(
      client,
      container,
      first.draft.key,
      MQTT.Task.WRITE_SCHEMAS,
    );
    const [next] = boundChannels(moved.config.targets[0]);
    expect(next).toBe(stored);
  });

  it("should give a field a new command channel, not the one of another task that writes its topic", async () => {
    const valve = await createFormatTarget([createField("setpoint", "float")]);
    const first = await renderWrite([valve.target]);
    const deployed = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      MQTT.Task.WRITE_SCHEMAS,
    );
    const [held] = boundChannels(deployed.config.targets[0]);
    expect(held).not.toBe(0);
    first.unmount();
    const pump = await createFormatTarget([createField("setpoint", "float")]);
    const second = await renderWrite([pump.target], { dev: first.dev });
    const { handle } = await client.channels.retrieve(held);
    fireEvent.click(await screen.findByRole("treeitem", { name: /^setpoint/ }));
    expect(await screen.findByPlaceholderText(`${handle}_2`)).toBeTruthy();
    const redeployed = await deployAndAwaitTask(
      client,
      second.container,
      second.draft.key,
      MQTT.Task.WRITE_SCHEMAS,
    );
    const [bound] = boundChannels(redeployed.config.targets[0]);
    expect(bound).not.toBe(0);
    expect(bound).not.toBe(held);
  });

  it("should let two targets send from one command channel", async () => {
    const dev = await createBroker(client);
    const value = createField("value", "float");
    const { target } = await createFormatTarget([value]);
    // The new channel of the second target would take this name, so the number that its
    // name gets shows that the form has the plan of the Core.
    const ch = await client.channels.create({
      name: `${dev.name}_plant_spare_set_value_cmd`,
      dataType: "float64",
    });
    const send = (key: string, topic: string, channel: channel.Key) => ({
      ...target,
      key,
      topic,
      message: {
        ...target.message,
        bindings: [
          icd.writeBindingZ.parse({ type: "channel", field: value.key, channel }),
        ],
      },
    });
    const { draft } = await renderWrite(
      [send("t1", "plant/valve/set", ch.key), send("t2", "plant/spare/set", 0)],
      { dev },
    );
    const [, second] = await screen.findAllByRole("treeitem", { name: /^value/ });
    fireEvent.click(second);
    await screen.findByPlaceholderText(`${ch.handle}_2`);
    await selectFromDropdown("New channel", ch.handle, "Search channels...");
    await waitFor(async () =>
      expect(await retrieveTargets(draft.key)).toMatchObject([
        { message: { bindings: [{ channel: ch.key }] } },
        { message: { bindings: [{ channel: ch.key }] } },
      ]),
    );
  });

  it("should cut a long topic at its end", async () => {
    await renderWrite([await createPlainTarget("t1", "plant/oven/setpoint/set")]);
    const item = await screen.findByRole("treeitem", { name: /plant\/oven/ });
    const label = within(item).getByText("plant/oven/setpoint/set");
    expect(getComputedStyle(label).direction).toBe("ltr");
  });

  it("should disable a target through its checkbox", async () => {
    const { draft } = await renderWrite([
      await createPlainTarget("t1", "plant/valve/set"),
    ]);
    const item = await screen.findByRole("treeitem", { name: /plant\/valve\/set/ });
    fireEvent.click(within(item).getByRole("checkbox", { name: "Enabled" }));
    await waitFor(async () =>
      expect(await retrieveTargets(draft.key)).toMatchObject([{ disabled: true }]),
    );
  });

  it("should show the planned command channel name of a field after a rename", async () => {
    const { target } = await createFormatTarget([createField("speed", "float")]);
    const { dev } = await renderWrite([
      { ...target, topic: "plant/valve-set" },
      { ...target, key: "t2", topic: "plant/valve_set" },
    ]);
    const prefix = `${channel.escapeInvalidName(dev.name)}_plant_valve_set`;
    const [, second] = await screen.findAllByRole("treeitem", { name: /^speed/ });
    fireEvent.click(second);
    await screen.findByPlaceholderText(`${prefix}_speed_cmd_2`);
    fireEvent.change(screen.getByDisplayValue("speed"), { target: { value: "rate" } });
    expect(await screen.findByPlaceholderText(`${prefix}_rate_cmd_2`)).toBeTruthy();
  });

  describe("the topic of a plain target", () => {
    it("should focus the topic of the prompt that adds a topic by name", async () => {
      await renderWrite();
      const topic = await promptTopic();
      await waitFor(() => expect(document.activeElement).toBe(topic));
    });

    it("should create no message until the topic prompt confirms", async () => {
      const { ic, message, target } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      const { draft } = await renderWrite([target]);
      fireEvent.change(await promptTopic(), { target: { value: "plant/kiln/set" } });
      expect((await client.icds.retrieve({ key: ic.key })).messages).toHaveLength(1);
      expect(await retrieveTargets(draft.key)).toHaveLength(1);
      fireEvent.click(screen.getByRole("button", { name: "Add" }));
      await waitFor(async () =>
        expect((await client.icds.retrieve({ key: ic.key })).messages).toMatchObject([
          { key: message.key },
          { name: "plant/kiln/set", payload: { format: "json", fields: [] } },
        ]),
      );
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { topic: "plant/valve/set" },
          { topic: "plant/kiln/set" },
        ]),
      );
    });

    it("should add nothing when the topic prompt is cancelled", async () => {
      const { ic, target } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      const { draft } = await renderWrite([target]);
      await promptTopic();
      // The prompt opens over the dialog, so its close button comes last.
      fireEvent.click(screen.getAllByRole("button", { name: "Close" }).at(-1)!);
      await waitFor(() => expect(screen.queryByPlaceholderText("Topic")).toBeNull());
      expect(screen.getByPlaceholderText("Search topics")).toBeTruthy();
      expect((await client.icds.retrieve({ key: ic.key })).messages).toHaveLength(1);
      expect(await retrieveTargets(draft.key)).toHaveLength(1);
    });

    it("should trim the topic that the prompt adds", async () => {
      const { draft } = await renderWrite();
      await addTopic("  plant/kiln/set  ");
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { topic: "plant/kiln/set" },
        ]),
      );
    });

    it("should not add a topic of only spaces", async () => {
      const { ic, target } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      const { draft } = await renderWrite([target]);
      fireEvent.change(await promptTopic(), { target: { value: "   " } });
      const add = screen.getByRole("button", { name: "Add" });
      expect(add.getAttribute("aria-disabled")).toBe("true");
      // The prompt opens over the dialog, so its close button comes last.
      fireEvent.click(screen.getAllByRole("button", { name: "Close" }).at(-1)!);
      await waitFor(() => expect(screen.queryByPlaceholderText("Topic")).toBeNull());
      expect((await client.icds.retrieve({ key: ic.key })).messages).toHaveLength(1);
      expect(await retrieveTargets(draft.key)).toHaveLength(1);
    });

    it("should name the message of a target added by name", async () => {
      const { draft } = await renderWrite();
      await addTopic("plant/kiln/set");
      await waitFor(async () =>
        expect(await messageNameOf(draft.key)).toBe("plant/kiln/set"),
      );
    });

    it("should keep the name that a user gave the message", async () => {
      const { draft } = await renderWrite();
      await addTopic("plant/kiln");
      const [target] = await waitForPlain(draft.key);
      await client.icds.dispatch(
        target.icd,
        icd.set({
          path: ["messages", target.message.message, "name"],
          value: "Kiln command",
        }),
      );
      await screen.findByRole("button", { name: /Kiln command/ });
      await setTopic("plant/kiln/set");
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          topic: "plant/kiln/set",
        }),
      );
      expect(await messageNameOf(draft.key)).toBe("Kiln command");
    });

    it("should keep the name of a message that the form did not make", async () => {
      const { target, message } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      const { draft } = await renderWrite([target]);
      await screen.findByText("Publish");
      await setTopic("plant/kiln/set");
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          topic: "plant/kiln/set",
        }),
      );
      expect(await messageNameOf(draft.key)).toBe(message.name);
    });
  });

  it("should name the ICD of each plain target in the redeploy tooltip", async () => {
    const first = await createPlainTarget("p1", "plant/a/set");
    const second = await createPlainTarget("p2", "plant/b/set");
    const { draft } = await renderWrite([
      first,
      createTagTarget("s1", "setpoint"),
      second,
    ]);
    const [a, b] = await retrieveNames(client, [first.icd, second.icd]);
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task or the ICDs ${a} and ${b} changed since deploy. Redeploy to apply.`,
    );
  });

  describe("Sparkplug B targets", () => {
    it("should say that deploying numbers a typed command channel name that another channel holds", async () => {
      const name = uniqueName("mqtt_cmd");
      await client.channels.create({ name, dataType: "float64", virtual: true });
      await renderWrite([
        createTagTarget("s1", "setpoint", { command: { type: "create", name } }),
      ]);
      fireEvent.click(await screen.findByRole("treeitem", { name: /setpoint/ }));
      expect(await screen.findByText(`Saves as ${name}_2`)).toBeTruthy();
      expect(screen.getByDisplayValue(name)).toBeTruthy();
    });

    it("should hold a typed command channel name as a channel to create, and an empty one as no command", async () => {
      const { draft } = await renderWrite([createTagTarget("s1", "setpoint")]);
      fireEvent.click(await screen.findByRole("treeitem", { name: /setpoint/ }));
      const input = await screen.findByPlaceholderText(/_plant_line1_setpoint_cmd$/);
      const name = uniqueName("oven_cmd");
      fireEvent.change(input, { target: { value: name } });
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { command: { type: "create", name } },
        ]),
      );
      fireEvent.change(input, { target: { value: "" } });
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { command: { type: "none" } },
        ]),
      );
    });

    it("should send a tag from the channel that the user picks", async () => {
      const ch = await newStoredChannel(client);
      const { draft } = await renderWrite([createTagTarget("s1", "setpoint")]);
      fireEvent.click(await screen.findByRole("treeitem", { name: /setpoint/ }));
      await selectFromDropdown("New channel", ch.handle, "Search channels...");
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { command: { type: "channel", channel: ch.key } },
        ]),
      );
      await selectFromDropdown(ch.handle, "Create channel");
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { command: { type: "none" } },
        ]),
      );
    });

    it("should show the format and the message of a target whose message is text", async () => {
      const target = await createPlainTarget("t1", "plant/valve/set");
      await renderWrite([target]);
      await screen.findByRole("treeitem", { name: /JSON.*plant\/valve\/set/ });
      await client.icds.dispatch(
        target.icd,
        icd.set({
          path: ["messages", target.message.message, "payload"],
          value: { format: "text", delimiter: ",", prefix: "", fields: [] },
        }),
      );
      const item = await screen.findByRole("treeitem", {
        name: /TEXT.*plant\/valve\/set/,
      });
      fireEvent.click(item);
      // The message format field shows the name of the message.
      await screen.findByRole("button", { name: /Command/ });
      await screen.findByText("Message has no fields");
      within(item).getByRole("img", { name: "Message has no fields" });
    });

    it("should list a tag by its edge node, with its command channel in its pane", async () => {
      const ch = await client.channels.create({
        name: uniqueName("mqtt_cmd"),
        dataType: "float64",
        virtual: true,
      });
      await renderWrite([
        await createPlainTarget("t1", "plant/valve/set"),
        createTagTarget("s1", "setpoint", {
          device: "ovenA",
          command: { type: "channel", channel: ch.key },
        }),
      ]);
      await screen.findByRole("treeitem", { name: /JSON.*plant\/valve\/set/ });
      fireEvent.click(
        screen.getByRole("treeitem", { name: /SpB.*plant\/line1\/ovenA\/setpoint/ }),
      );
      await screen.findByDisplayValue(ch.handle);
    });

    it("should focus the group of a tag added by name", async () => {
      await renderWrite();
      const dialog = await openAddTargets();
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      fireEvent.click(await dialog.findByRole("button", { name: "Add a tag by name" }));
      const group = await screen.findByLabelText(/^Group/);
      await waitFor(() => expect(document.activeElement).toBe(group));
    });

    it("should add a tag by name and select its Sparkplug B type", async () => {
      const { draft } = await renderWrite();
      await screen.findByText("No targets");
      await addTag();
      expect(
        screen.getByRole<HTMLInputElement>("textbox", { name: "Device" }).placeholder,
      ).toBe("None");
      expect(screen.queryByText("JSON type")).toBeNull();
      await selectFromDropdown("Double", "DateTime");
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          { type: "sparkplug", tagType: "date_time", command: { type: "none" } },
        ]),
      );
    });

    it("should duplicate a tag with no command channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("mqtt_cmd"),
        dataType: "float32",
        virtual: true,
      });
      const { draft } = await renderWrite([
        createTagTarget("s1", "setpoint", {
          command: { type: "channel", channel: ch.key },
          tagType: "float",
        }),
      ]);
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /setpoint/ }));
      fireEvent.click(await screen.findByText("Duplicate"));
      await waitFor(async () => {
        const targets = await retrieveTargets(draft.key);
        expect(targets).toMatchObject([
          { key: "s1", command: { type: "channel", channel: ch.key } },
          { tag: "setpoint", tagType: "float", command: { type: "none" } },
        ]);
        expect(targets[1].key).not.toBe("s1");
      });
    });
  });

  describe("folder of the command channel of a tag", () => {
    const renderCommand = async (command: mqtt.WriteCommand) => {
      const { draft } = await renderWrite([
        createTagTarget("s1", "setpoint", { command }),
      ]);
      const awaitCommands = async (...commands: mqtt.WriteCommand[]) =>
        await waitFor(async () =>
          expect(await retrieveTargets(draft.key)).toMatchObject(
            commands.map((command) => ({ command })),
          ),
        );
      const item = await screen.findByRole("treeitem", { name: /setpoint/ });
      return { item, awaitCommands };
    };

    const createFolder = async () =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    it("should be the picked one for a new channel", async () => {
      const { name } = await createFolder();
      const { item, awaitCommands } = await renderCommand({
        type: "create",
        name: "tank.set",
      });
      await moveToFolder(item, name);
      await awaitCommands({ type: "create", name: `${name}.set` });
    });

    it("should be the picked one for a channel with no name", async () => {
      const { name } = await createFolder();
      const { item, awaitCommands } = await renderCommand({ type: "none" });
      await moveToFolder(item, name);
      await awaitCommands({ type: "create", name: `${name}.` });
    });

    it("should be the picked one for a channel that exists", async () => {
      const folder = await createFolder();
      const ch = await client.channels.create({
        name: uniqueName("mqtt_cmd"),
        dataType: "float32",
        virtual: true,
      });
      const command: mqtt.WriteCommand = { type: "channel", channel: ch.key };
      const { item, awaitCommands } = await renderCommand(command);
      await moveToFolder(item, folder.name);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).group).toBe(folder.key),
      );
      await awaitCommands(command);
    });

    it("should be that of the copied tag for a duplicate", async () => {
      const command: mqtt.WriteCommand = { type: "create", name: "tank.set" };
      const { item, awaitCommands } = await renderCommand(command);
      fireEvent.contextMenu(item);
      fireEvent.click(await screen.findByText("Duplicate"));
      await awaitCommands(command, { type: "create", name: "tank." });
    });

    it("should be that of the last tag for one added with a topic selected", async () => {
      const command: mqtt.WriteCommand = { type: "create", name: "tank.set" };
      const { draft } = await renderWrite([
        createTagTarget("s1", "setpoint", { command }),
        await createPlainTarget("t1", "plant/valve/set"),
      ]);
      fireEvent.click(
        await screen.findByRole("treeitem", { name: /plant\/valve\/set/ }),
      );
      await addTag();
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[2]).toMatchObject({
          command: { type: "create", name: "tank." },
        }),
      );
    });

    it("should be that of the selected field of a topic for an added one", async () => {
      const setpoint = createField("valve", "float");
      const { target } = await createFormatTarget([setpoint]);
      target.message.bindings = [
        { type: "channel", field: setpoint.key, channel: 0, name: "kiln.valve" },
      ];
      const command: mqtt.WriteCommand = { type: "create", name: "tank.set" };
      const { draft } = await renderWrite([
        target,
        createTagTarget("s1", "setpoint", { command }),
      ]);
      fireEvent.click(await screen.findByRole("treeitem", { name: /^valve/ }));
      await addTag();
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[2]).toMatchObject({
          command: { type: "create", name: "kiln." },
        }),
      );
    });

    it("should be that of the last tag for an added one", async () => {
      const command: mqtt.WriteCommand = { type: "create", name: "tank.set" };
      const { awaitCommands } = await renderCommand(command);
      await addTag();
      await awaitCommands(command, { type: "create", name: "tank." });
    });
  });

  describe("binding the fields of a plain target", () => {
    /** Selects a field in the tree, and returns the section that fills it. */
    const fieldGroup = async (name: string) => {
      fireEvent.click(
        await screen.findByRole("treeitem", { name: new RegExp(`^${name}`) }),
      );
      return within(await screen.findByRole("group", { name: "Source" }));
    };

    it("should put each field with no default on a channel when a message is picked", async () => {
      const { target, message: first } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const setpoint = createField("setpoint", "float");
      const mode = createField("mode", "string", { default: "auto" });
      const { ic, message } = await createFormat([setpoint, mode]);
      const { draft } = await renderWrite([target]);
      await pickMessageFormat(first.name, message.name, ic.name);
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
            },
          },
        ]),
      );
      const modeGroup = await fieldGroup(mode.name);
      expect(modeGroup.getByText('Sends its default, "auto"')).toBeTruthy();
    });

    it("should send the write time from a timestamp field with no default when a message is picked", async () => {
      const { target, message: first } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const setpoint = createField("setpoint", "float");
      const time = createField("time", "timestamp", { timeFormat: "unix_ms" });
      const { ic, message } = await createFormat([setpoint, time]);
      const { draft } = await renderWrite([target]);
      await pickMessageFormat(first.name, message.name, ic.name);
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
            },
          },
        ]),
      );
      const [saved] = await client.icds.retrieve([ic.key]);
      expect(ICD.jsonFields(saved.messages[0])[1]).toMatchObject({
        key: time.key,
        default: { type: "now" },
      });
    });

    it("should put a timestamp field of a picked message on a channel when the user cannot update its ICD", async () => {
      const { target, message: first } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const setpoint = createField("setpoint", "float");
      const time = createField("time", "timestamp", { timeFormat: "unix_ms" });
      const { ic, message } = await createFormat([setpoint, time]);
      const { draft } = await renderWrite([target], {
        as: await createICDReaderClient(client),
      });
      await pickMessageFormat(first.name, message.name, ic.name);
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [
                { type: "channel", field: setpoint.key, channel: 0 },
                { type: "channel", field: time.key, channel: 0 },
              ],
            },
          },
        ]),
      );
      const [saved] = await client.icds.retrieve([ic.key]);
      expect(ICD.jsonFields(saved.messages[0])[1].default).toBeUndefined();
    });

    it("should put the fields of a picked text message on channels", async () => {
      const { target, message } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const { level, message: text, ic: textICD } = await createTextFormat(client);
      const { draft } = await renderWrite([target]);
      await pickMessageFormat(message.name, text.name, textICD.name);
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            icd: textICD.key,
            message: {
              message: text.key,
              bindings: [{ type: "channel", field: level.key, channel: 0 }],
            },
          },
        ]),
      );
    });

    /**
     * Renders a target that sends a message of the payload, with the bindings that a
     * pick of the message starts with, and waits for its tree item.
     */
    const renderPayload = async (payload: icd.Message["payload"]) => {
      const message = icd.messageZ.parse({ name: "Command", payload });
      const ic = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const target = mqtt.plainWriteTargetZ.parse({
        type: "plain",
        key: "t1",
        topic: "plant/valve/set",
        icd: ic.key,
        message: ICD.Write.create(message),
      });
      const rendered = await renderWrite([target]);
      await screen.findByRole("treeitem", { name: /plant\/valve\/set/ });
      return rendered;
    };

    it("should list each field of a binary message but its identifier", async () => {
      const id = icd.binaryFieldZ.parse({
        key: uuid.create(),
        name: "id",
        kind: "unsigned",
        startBit: 0,
        bitLength: 8,
      });
      const valve = icd.binaryFieldZ.parse({
        key: uuid.create(),
        name: "valve",
        kind: "unsigned",
        startBit: 8,
        bitLength: 8,
      });
      await renderPayload({
        format: "binary",
        identifier: {
          type: "field",
          field: id.key,
          value: { type: "unsigned", value: "4" },
        },
        fields: [id, valve],
      });
      await fieldGroup(valve.name);
      expect(screen.getByLabelText("Start bit")).toBeTruthy();
      expect(screen.queryByRole("treeitem", { name: /^id/ })).toBeNull();
    });

    it("should send a fixed float value for a text field set to Value", async () => {
      const [level, flow] = [1, 2].map((position) =>
        icd.textFieldZ.parse({
          key: uuid.create(),
          name: position === 1 ? "level" : "flow",
          encoding: "delimited",
          position,
        }),
      );
      const { draft } = await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [level, flow],
      });
      const flowGroup = await fieldGroup(flow.name);
      fireEvent.click(flowGroup.getByRole("button", { name: "Value" }));
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: level.key, channel: 0 },
              { type: "value", field: flow.key, value: { type: "float", value: 0 } },
            ],
          },
        }),
      );
    });

    it("should put a field on a channel in the folder of the last one", async () => {
      const setpoint = createField("setpoint", "float");
      const ramp = createField("ramp", "float", { default: 0 });
      const { target } = await createFormatTarget([setpoint, ramp]);
      target.message.bindings = [
        { type: "channel", field: setpoint.key, channel: 0, name: "tank.set" },
      ];
      const { draft } = await renderWrite([target]);
      const group = await fieldGroup(ramp.name);
      fireEvent.click(await group.findByRole("button", { name: "Channel" }));
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            message: {
              bindings: [
                { field: setpoint.key, name: "tank.set" },
                { field: ramp.key, name: "tank." },
              ],
            },
          },
        ]),
      );
    });

    /** Creates the integer field valve, with the words CLOSED for 0 and OPEN for 1. */
    const createWordField = async (rest: Partial<icd.JSONField> = {}) => {
      const e = await client.enumerations.create({
        name: uniqueName("Valve"),
        entries: [
          { key: "closed", value: 0, name: "Closed" },
          { key: "open", value: 1, name: "Open" },
        ],
      });
      return createField("valve", "integer", {
        states: {
          enumeration: e.key,
          words: [
            { text: "CLOSED", entry: "closed" },
            { text: "OPEN", entry: "open" },
          ],
        },
        ...rest,
      });
    };

    it("should show the word that a field with words sends as its default", async () => {
      const valve = await createWordField({ default: "1" });
      const setpoint = createField("setpoint", "float");
      await renderPayload({ format: "json", fields: [setpoint, valve] });
      const group = await fieldGroup(valve.name);
      fireEvent.click(group.getByRole("button", { name: "Default" }));
      expect(await group.findByText("Sends its default, OPEN")).toBeTruthy();
    });

    it("should send the value of the entry whose word the user picks", async () => {
      const valve = await createWordField();
      const setpoint = createField("setpoint", "float");
      const { draft } = await renderPayload({
        format: "json",
        fields: [setpoint, valve],
      });
      const group = await fieldGroup(valve.name);
      fireEvent.click(group.getByRole("button", { name: "Value" }));
      fireEvent.click(await screen.findByRole("button", { name: /^Value.*CLOSED/ }));
      fireEvent.click(await screen.findByRole("option", { name: "OPEN" }));
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: expect.arrayContaining([
              {
                type: "value",
                field: valve.key,
                value: { type: "integer", value: "1" },
              },
            ]),
          },
        }),
      );
    });

    it("should start the fixed value of a field with words at the first entry with a word", async () => {
      const e = await client.enumerations.create({
        name: uniqueName("Level"),
        entries: [
          { key: "low", value: 1, name: "Low" },
          { key: "high", value: 2, name: "High" },
        ],
      });
      const level = createField("level", "integer", {
        states: { enumeration: e.key, words: [{ text: "HIGH", entry: "high" }] },
      });
      const setpoint = createField("setpoint", "float");
      const { draft } = await renderPayload({
        format: "json",
        fields: [setpoint, level],
      });
      const group = await fieldGroup(level.name);
      await screen.findByText("High");
      fireEvent.click(group.getByRole("button", { name: "Value" }));
      expect(await screen.findByRole("button", { name: /^Value.*HIGH/ })).toBeTruthy();
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: expect.arrayContaining([
              {
                type: "value",
                field: level.key,
                value: { type: "integer", value: "2" },
              },
            ]),
          },
        }),
      );
    });

    it("should add a binary field after the last bit from the menu of a target, with the focus on its name", async () => {
      const count = icd.binaryFieldZ.parse({
        key: uuid.create(),
        name: "count",
        kind: "unsigned",
        startBit: 0,
        bitLength: 8,
      });
      const { draft } = await renderPayload({ format: "binary", fields: [count] });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /BINARY.*plant\/valve\/set/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add field" }));
      await screen.findByRole("treeitem", { name: /^Field 2/ });
      const name = await screen.findByDisplayValue("Field 2");
      await waitFor(() => expect(document.activeElement).toBe(name));
      expect(screen.getByLabelText("Start bit")).toHaveProperty("value", "8");
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: { bindings: [{ field: count.key }, { type: "channel" }] },
        }),
      );
    });

    it("should add a text field from the menu of a target, with the focus on its name", async () => {
      const level = icd.textFieldZ.parse({
        name: "level",
        encoding: "delimited",
        position: 1,
      });
      await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [level],
      });
      fireEvent.contextMenu(
        await screen.findByRole("treeitem", { name: /TEXT.*plant\/valve\/set/ }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Add field" }));
      const name = await screen.findByDisplayValue("Field 2");
      await waitFor(() => expect(document.activeElement).toBe(name));
      expect(screen.getByLabelText("Position")).toHaveProperty("value", "2");
    });

    it("should warn about a binary message whose only other field leaves its ICD", async () => {
      const [id, valve] = ["id", "valve"].map((name, i) =>
        icd.binaryFieldZ.parse({
          name,
          kind: "unsigned",
          startBit: i * 8,
          bitLength: 8,
        }),
      );
      const { draft } = await renderPayload({
        format: "binary",
        identifier: {
          type: "field",
          field: id.key,
          value: { type: "unsigned", value: "4" },
        },
        fields: [id, valve],
      });
      const [target] = await retrieveTargets(draft.key);
      if (target.type !== "plain") throw new Error("expected a plain target");
      await removeField(
        client,
        { icd: target.icd, message: target.message.message },
        valve,
      );
      const item = await screen.findByRole("treeitem", {
        name: /BINARY.*plant\/valve\/set/,
      });
      fireEvent.click(item);
      const warning = "Message has only its identifier field";
      await screen.findByText(warning);
      within(item).getByRole("img", { name: warning });
    });

    describe("a multiplexed binary message", () => {
      /**
       * @returns mode, a field that each value of mode selects, and count, which the
       * message always sends.
       */
      const createMultiplexed = (mode: Partial<icd.BinaryField> = {}) => {
        const modeField = icd.binaryFieldZ.parse({
          key: uuid.create(),
          name: "mode",
          kind: "unsigned",
          startBit: 0,
          bitLength: 8,
          ...mode,
        });
        const [low, high] = [1, 2].map((value) =>
          icd.binaryFieldZ.parse({
            key: uuid.create(),
            name: value === 1 ? "low" : "high",
            kind: "unsigned",
            startBit: 8,
            bitLength: 8,
            multiplexor: modeField.key,
            multiplexValues: [value],
          }),
        );
        const count = icd.binaryFieldZ.parse({
          key: uuid.create(),
          name: "count",
          kind: "unsigned",
          startBit: 16,
          bitLength: 8,
        });
        return { mode: modeField, low, high, fields: [modeField, low, high, count] };
      };

      it("should say that the task does not send a field that a fixed multiplexor never selects", async () => {
        const { high, fields } = createMultiplexed({ default: "1" });
        await renderPayload({ format: "binary", fields });
        const group = await fieldGroup(high.name);
        await group.findByText(
          "A fixed multiplexor does not select this field, so the task does not send it",
        );
        expect(group.queryByText(/Sends its default/)).toBeNull();
        expect(group.queryByText(/needs a channel or a value/)).toBeNull();
        expect(group.queryByRole("button", { name: "Channel" })).toBeNull();
      });

      it("should mark a field that a fixed multiplexor never selects as not sent in the tree", async () => {
        const { fields } = createMultiplexed({ default: "1" });
        await renderPayload({ format: "binary", fields });
        const item = await screen.findByRole("treeitem", { name: /^high/ });
        expect((await within(item).findByText("Not sent")).classList).not.toContain(
          "lyra--status-error",
        );
        expect(within(item).queryByText("Default")).toBeNull();
        const modeItem = screen.getByRole("treeitem", { name: /^mode/ });
        within(modeItem).getByText("Default");
      });

      it("should move the channel to the field that each fixed value selects", async () => {
        const { mode, low, high, fields } = createMultiplexed();
        const count = fields[3];
        const { draft } = await renderPayload({ format: "binary", fields });
        const group = await fieldGroup(mode.name);
        fireEvent.click(group.getByRole("button", { name: "Value" }));
        const fix = async (value: string, selected: icd.BinaryField) => {
          const input = await group.findByLabelText("Value");
          fireEvent.change(input, { target: { value } });
          fireEvent.blur(input);
          await waitFor(async () => {
            const [target] = await retrieveTargets(draft.key);
            const bindings = target.type === "plain" ? target.message.bindings : [];
            expect(bindings.find((b) => b.field === mode.key)).toMatchObject({
              type: "value",
              value: { value },
            });
            const channels = bindings.filter((b) => b.type === "channel");
            expect(new Set(channels.map((b) => b.field))).toEqual(
              new Set([count.key, selected.key]),
            );
          });
        };
        await fix("2", high);
        await fix("1", low);
        await fix("2", high);
      });

      it("should move no channel while the user types a fixed value of the multiplexor", async () => {
        const { mode, low, fields } = createMultiplexed();
        await renderPayload({ format: "binary", fields });
        const group = await fieldGroup(mode.name);
        fireEvent.click(group.getByRole("button", { name: "Value" }));
        const input = await group.findByLabelText("Value");
        fireEvent.change(input, { target: { value: "1" } });
        fireEvent.blur(input);
        const sent = () =>
          within(
            screen.getByRole("treeitem", { name: new RegExp(`^${low.name}`) }),
          ).queryByText("Not sent") == null;
        await waitFor(() => expect(sent()).toBe(true));
        // An empty value reads as 0, which selects neither low nor high.
        fireEvent.change(input, { target: { value: "" } });
        expect(sent()).toBe(true);
      });

      it("should let the user remove the channel of a field that a new default of the multiplexor never selects", async () => {
        const {
          mode,
          low,
          high,
          fields: created,
        } = createMultiplexed({
          default: "1",
        });
        const count = created[3];
        const fields = [
          mode,
          low,
          icd.binaryFieldZ.parse({ ...high, default: "0" }),
          count,
        ];
        const { draft } = await renderPayload({ format: "binary", fields });
        const [target] = await retrieveTargets(draft.key);
        if (target.type !== "plain") throw new Error("expected a plain target");
        await setField(
          client,
          { icd: target.icd, message: target.message.message },
          icd.binaryFieldZ.parse({ ...mode, default: "2" }),
        );
        await screen.findByText("Task cannot start");
        const group = await fieldGroup(low.name);
        await group.findByText(
          "A fixed multiplexor does not select this field, so it cannot take a channel",
        );
        fireEvent.click(group.getByRole("button", { name: "Remove channel" }));
        await waitFor(async () => {
          const [saved] = await retrieveTargets(draft.key);
          const bindings = saved.type === "plain" ? saved.message.bindings : [];
          expect(bindings.map((b) => b.field)).toEqual([count.key]);
        });
      });

      /**
       * Renders a target that sends a message of fields with bindings, and returns the
       * draft and the keys of the ICD and the message.
       */
      const renderBound = async (
        fields: icd.BinaryField[],
        bindings: icd.WriteBinding[],
        options: RenderWriteOptions = {},
      ) => {
        const message = icd.messageZ.parse({
          name: "Command",
          payload: { format: "binary", fields },
        });
        const ic = await client.icds.create({
          name: uniqueName("format"),
          messages: [message],
        });
        const { draft } = await renderWrite(
          [
            mqtt.plainWriteTargetZ.parse({
              type: "plain",
              key: "t1",
              topic: "plant/valve/set",
              icd: ic.key,
              message: { message: message.key, bindings },
            }),
          ],
          options,
        );
        await screen.findByRole("treeitem", { name: /plant\/valve\/set/ });
        return { draft, keys: { icd: ic.key, message: message.key } };
      };

      it("should keep the only channel on a field that the multiplexor stops selecting, and move it from the target", async () => {
        const { mode, low, high, fields } = createMultiplexed({ default: "1" });
        const defaulted = fields.map((f) =>
          f.key === mode.key ? f : icd.binaryFieldZ.parse({ ...f, default: "0" }),
        );
        const { draft, keys } = await renderBound(defaulted, [
          { type: "channel", field: low.key, channel: 0, name: "tank.low" },
        ]);
        await setField(client, keys, icd.binaryFieldZ.parse({ ...mode, default: "2" }));
        await screen.findByText("Task cannot start");
        const group = await fieldGroup(low.name);
        await group.findByText(
          "A fixed multiplexor does not select this field, so it cannot take a channel",
        );
        expect(
          group
            .getByRole("button", { name: "Remove channel" })
            .getAttribute("aria-disabled"),
        ).toBe("true");
        group.getByText("A message needs at least one field on a channel");
        const lowItem = screen.getByRole("treeitem", {
          name: new RegExp(`^${low.name}`),
        });
        expect(within(lowItem).getByText("Not sent").classList).toContain(
          "lyra--status-error",
        );
        fireEvent.click(
          await screen.findByRole("treeitem", { name: /plant\/valve\/set/ }),
        );
        const heading = await screen.findByText(
          "This message sends no field on a channel",
        );
        expect(heading.classList).toContain("lyra--status-error");
        fireEvent.click(
          screen.getByRole("button", { name: `Put ${high.name} on a channel` }),
        );
        await waitFor(async () => {
          const [saved] = await retrieveTargets(draft.key);
          const bindings = saved.type === "plain" ? saved.message.bindings : [];
          expect(bindings).toEqual([
            { type: "channel", field: high.key, channel: 0, name: "tank." },
          ]);
        });
        await waitFor(() => expect(screen.queryByText("Task cannot start")).toBeNull());
      });

      it("should put a field that the default of the multiplexor selects in the folder of the multiplexor", async () => {
        const { mode, low, high, fields } = createMultiplexed({ default: "1" });
        const count = fields[3];
        const defaulted = fields.map((f) =>
          f.key === low.key || f.key === high.key
            ? icd.binaryFieldZ.parse({ ...f, default: "0" })
            : f,
        );
        const { draft, keys } = await renderBound(defaulted, [
          { type: "channel", field: mode.key, channel: 0, name: "tank.mode" },
          { type: "channel", field: count.key, channel: 0, name: "count" },
        ]);
        // With no default, low needs a channel when the multiplexor selects it.
        await setField(client, keys, low);
        await screen.findByText("Task cannot start");
        const group = await fieldGroup(mode.name);
        fireEvent.click(await group.findByRole("button", { name: "Default" }));
        await waitFor(async () =>
          expect(await retrieveTargets(draft.key)).toMatchObject([
            {
              message: {
                bindings: [
                  { field: count.key, name: "count" },
                  { field: low.key, name: "tank." },
                ],
              },
            },
          ]),
        );
      });

      it("should keep a fixed value of the multiplexor that selects no field on a channel in the form, unsaved, until the next edit", async () => {
        const { mode, low, high, fields } = createMultiplexed();
        const count = icd.binaryFieldZ.parse({ ...fields[3], default: "0" });
        const bindings: icd.WriteBinding[] = [
          { type: "value", field: mode.key, value: { type: "unsigned", value: "1" } },
          { type: "channel", field: low.key, channel: 0, name: "" },
        ];
        const { draft } = await renderBound([...fields.slice(0, 3), count], bindings);
        const group = await fieldGroup(mode.name);
        const input = await group.findByLabelText<HTMLInputElement>("Value");
        fireEvent.change(input, { target: { value: "3" } });
        fireEvent.blur(input);
        const refused =
          "This value selects no field on a channel. A message needs at least one field on a channel.";
        expect((await group.findByText(refused)).classList).toContain(
          "lyra--status-error",
        );
        expect(input.value).toBe("3");
        expect(group.getByRole("button", { name: "Value" }).classList).toContain(
          "lyra--selected",
        );
        const [saved] = await retrieveTargets(draft.key);
        expect(saved.type === "plain" ? saved.message.bindings : []).toEqual(bindings);
        fireEvent.change(input, { target: { value: "2" } });
        fireEvent.blur(input);
        await waitFor(() => expect(group.queryByText(refused)).toBeNull());
        await waitFor(async () => {
          const [next] = await retrieveTargets(draft.key);
          const held = next.type === "plain" ? next.message.bindings : [];
          expect(held.find((b) => b.field === mode.key)).toMatchObject({
            value: { value: "2" },
          });
          expect(held.find((b) => b.field === high.key)).toMatchObject({
            type: "channel",
          });
        });
      });

      it("should keep Default unsaved, with an error, when the default of the multiplexor selects no field on a channel", async () => {
        const { mode, low, fields } = createMultiplexed({ default: "2" });
        const defaulted = fields.map((f) =>
          f.key === mode.key || f.key === low.key
            ? f
            : icd.binaryFieldZ.parse({ ...f, default: "0" }),
        );
        const bindings: icd.WriteBinding[] = [
          { type: "value", field: mode.key, value: { type: "unsigned", value: "1" } },
          { type: "channel", field: low.key, channel: 0, name: "" },
        ];
        const { draft } = await renderBound(defaulted, bindings);
        const group = await fieldGroup(mode.name);
        fireEvent.click(await group.findByRole("button", { name: "Default" }));
        const refused =
          "The default of this field selects no field on a channel. A message needs at least one field on a channel.";
        expect((await group.findByText(refused)).classList).toContain(
          "lyra--status-error",
        );
        expect(group.queryByText(/Sends its default/)).toBeNull();
        expect(group.getByRole("button", { name: "Default" }).classList).toContain(
          "lyra--selected",
        );
        const [saved] = await retrieveTargets(draft.key);
        expect(saved.type === "plain" ? saved.message.bindings : []).toEqual(bindings);
        fireEvent.click(group.getByRole("button", { name: "Value" }));
        await waitFor(() => expect(group.queryByText(refused)).toBeNull());
      });

      it("should show a field that a multiplexor on a channel can select, with no binding and no default, as an error", async () => {
        const { mode, low, fields } = createMultiplexed();
        const defaulted = fields.map((f) =>
          f.key === mode.key ? f : icd.binaryFieldZ.parse({ ...f, default: "0" }),
        );
        const { keys } = await renderBound(defaulted, [
          { type: "channel", field: mode.key, channel: 0, name: "" },
        ]);
        await setField(client, keys, low);
        await screen.findByText("Task cannot start");
        const group = await fieldGroup(low.name);
        expect(
          (
            await group.findByText(
              "This field has no default, so it needs a channel or a value",
            )
          ).classList,
        ).toContain("lyra--status-error");
        const item = within(screen.getByRole("treeitem", { name: /^low/ }));
        expect(item.getByText("No source").classList).toContain("lyra--status-error");
      });

      it("should offer no Remove channel or Reset value in a read-only form", async () => {
        const { mode, low, fields } = createMultiplexed({ default: "1" });
        const count = icd.binaryFieldZ.parse({ ...fields[3], default: "0" });
        const defaulted = [
          mode,
          low,
          icd.binaryFieldZ.parse({ ...fields[2], default: "0" }),
          count,
        ];
        const { keys } = await renderBound(
          defaulted,
          [
            { type: "channel", field: low.key, channel: 0, name: "" },
            {
              type: "value",
              field: count.key,
              value: { type: "unsigned", value: "1" },
            },
          ],
          { as: await createTestClientWithRole(client, "Viewer") },
        );
        await setField(client, keys, icd.binaryFieldZ.parse({ ...mode, default: "2" }));
        await setField(
          client,
          keys,
          icd.binaryFieldZ.parse({ ...count, kind: "integer" }),
        );
        const lowGroup = await fieldGroup(low.name);
        await lowGroup.findByText(
          "A fixed multiplexor does not select this field, so it cannot take a channel",
        );
        expect(lowGroup.queryByRole("button", { name: "Remove channel" })).toBeNull();
        const countGroup = await fieldGroup(count.name);
        await countGroup.findByText(
          "The type of this field changed, so its value no longer fits",
        );
        expect(countGroup.queryByRole("button", { name: "Reset value" })).toBeNull();
      });

      it("should let the user reset a fixed value of a field that the task does not send", async () => {
        const { high, fields } = createMultiplexed({ default: "1" });
        const message = icd.messageZ.parse({
          name: "Command",
          payload: { format: "binary", fields },
        });
        const ic = await client.icds.create({
          name: uniqueName("format"),
          messages: [message],
        });
        const created = ICD.Write.create(message);
        const { draft } = await renderWrite([
          mqtt.plainWriteTargetZ.parse({
            type: "plain",
            key: "t1",
            topic: "plant/valve/set",
            icd: ic.key,
            message: {
              ...created,
              bindings: [
                ...created.bindings,
                {
                  type: "value",
                  field: high.key,
                  value: { type: "unsigned", value: "2" },
                },
              ],
            },
          }),
        ]);
        await setField(
          client,
          { icd: ic.key, message: message.key },
          icd.binaryFieldZ.parse({ ...high, kind: "integer" }),
        );
        await screen.findByText("Task cannot start");
        const group = await fieldGroup(high.name);
        await group.findByText(
          "A fixed multiplexor does not select this field, so the task does not send it",
        );
        await group.findByText(
          "The type of this field changed, so its value no longer fits",
        );
        fireEvent.click(group.getByRole("button", { name: "Reset value" }));
        await waitFor(async () => {
          const [saved] = await retrieveTargets(draft.key);
          const bindings = saved.type === "plain" ? saved.message.bindings : [];
          expect(bindings.find((b) => b.field === high.key)).toMatchObject({
            type: "value",
            value: { type: "integer" },
          });
        });
        await waitFor(() => expect(screen.queryByText("Task cannot start")).toBeNull());
      });
    });

    it("should say how the task writes a text field", async () => {
      const level = icd.textFieldZ.parse({
        key: uuid.create(),
        name: "level",
        encoding: "delimited",
        position: 1,
      });
      await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [level],
      });
      await fieldGroup(level.name);
      expect(screen.getByText("Written by")).toBeTruthy();
      expect(screen.queryByText("Read by")).toBeNull();
    });

    it("should offer no Duplicate on a text field", async () => {
      const level = icd.textFieldZ.parse({
        key: uuid.create(),
        name: "level",
        encoding: "delimited",
        position: 1,
      });
      await renderPayload({
        format: "text",
        delimiter: ",",
        prefix: "",
        fields: [level],
      });
      fireEvent.contextMenu(await screen.findByRole("treeitem", { name: /^level/ }));
      expect(await screen.findByText("Delete from ICD")).toBeTruthy();
      expect(screen.queryByText("Duplicate")).toBeNull();
    });

    it("should send a fixed value for a field set to Value", async () => {
      const setpoint = createField("setpoint", "float");
      const mode = createField("mode", "string");
      const { target } = await createFormatTarget([setpoint, mode]);
      const { draft } = await renderWrite([target]);
      const modeGroup = await fieldGroup(mode.name);
      fireEvent.click(modeGroup.getByRole("button", { name: "Value" }));
      const input = await modeGroup.findByRole("textbox");
      fireEvent.change(input, { target: { value: "auto" } });
      fireEvent.blur(input);
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            message: {
              bindings: [
                { type: "channel", field: setpoint.key, channel: 0 },
                {
                  type: "value",
                  field: mode.key,
                  value: { type: "string", value: "auto" },
                },
              ],
            },
          },
        ]),
      );
    });

    it("should let a field that sends its default take a fixed value", async () => {
      const setpoint = createField("setpoint", "float");
      const mode = createField("mode", "string", { default: "auto" });
      const { target } = await createFormatTarget([setpoint, mode]);
      const { draft } = await renderWrite([target]);
      const modeGroup = await fieldGroup(mode.name);
      fireEvent.click(modeGroup.getByRole("button", { name: "Value" }));
      await modeGroup.findByRole("textbox");
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key },
              { type: "value", field: mode.key, value: { type: "string", value: "" } },
            ],
          },
        }),
      );
    });

    it("should show a field with no binding that loses its default as an error, until it takes a value", async () => {
      const setpoint = createField("setpoint", "float");
      const mode = createField("mode", "string", { default: "auto" });
      const { target } = await createFormatTarget([setpoint, mode]);
      const { draft } = await renderWrite([target]);
      const modeGroup = await fieldGroup(mode.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
      const help = "This field has no default, so it needs a channel or a value";
      expect((await modeGroup.findByText(help)).classList).toContain(
        "lyra--status-error",
      );
      expect(modeGroup.queryByText(/Sends its default/)).toBeNull();
      const item = within(screen.getByRole("treeitem", { name: /^mode/ }));
      expect(item.getByText("No source").classList).toContain("lyra--status-error");
      fireEvent.click(modeGroup.getByRole("button", { name: "Value" }));
      await waitFor(() => expect(modeGroup.queryByText(help)).toBeNull());
      expect(item.getByText("Value")).toBeTruthy();
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key },
              { type: "value", field: mode.key, value: { type: "string", value: "" } },
            ],
          },
        }),
      );
    });

    it("should start a fixed value inside the min and max of its field", async () => {
      const setpoint = createField("setpoint", "float");
      const low = createField("low", "float", { min: 5 });
      const high = createField("high", "integer", { max: -2.5 });
      // Each limit maps to a raw value through the scale and offset of its field.
      const scaled = createField("scaled", "float", { scale: 0.1, min: 5 });
      const shifted = createField("shifted", "integer", { offset: 10, max: 5 });
      const flipped = createField("flipped", "float", { scale: -2, min: 10 });
      const fields = [setpoint, low, high, scaled, shifted, flipped];
      const { target } = await createFormatTarget(fields);
      const { draft } = await renderWrite([target]);
      for (const field of fields.slice(1))
        fireEvent.click(
          (await fieldGroup(field.name)).getByRole("button", { name: "Value" }),
        );
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key },
              { type: "value", field: low.key, value: { type: "float", value: 5 } },
              {
                type: "value",
                field: high.key,
                value: { type: "integer", value: "-3" },
              },
              { type: "value", field: scaled.key, value: { type: "float", value: 50 } },
              {
                type: "value",
                field: shifted.key,
                value: { type: "integer", value: "-5" },
              },
              {
                type: "value",
                field: flipped.key,
                value: { type: "float", value: -5 },
              },
            ],
          },
        }),
      );
    });

    describe("when the message changes in the ICD", () => {
      const messageOf = ({ icd: key, message }: MQTT.Task.PlainWriteTarget) => ({
        icd: key,
        message: message.message,
      });

      it("should mark the target when the last field leaves the message", async () => {
        const setpoint = createField("setpoint", "float");
        const { target } = await createFormatTarget([setpoint]);
        await renderWrite([target]);
        const item = await screen.findByRole("treeitem", { name: /plant\/valve\/set/ });
        expect(
          within(item).queryByRole("img", { name: "Message has no fields" }),
        ).toBeNull();
        await removeField(client, messageOf(target), setpoint);
        await within(item).findByRole("img", { name: "Message has no fields" });
      });

      it("should warn when the last field leaves the message", async () => {
        const setpoint = createField("setpoint", "float");
        const { target } = await createFormatTarget([setpoint]);
        await renderWrite([target]);
        await screen.findByRole("treeitem", { name: /^setpoint/ });
        await removeField(client, messageOf(target), setpoint);
        await screen.findByText("Message has no fields");
      });

      it("should drop the binding of a field that leaves the message", async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string");
        const { target } = await createFormatTarget([setpoint, mode]);
        const { draft } = await renderWrite([target]);
        await fieldGroup(mode.name);
        await removeField(client, messageOf(target), mode);
        await waitFor(async () =>
          expect((await retrieveTargets(draft.key))[0]).toMatchObject({
            message: {
              bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
            },
          }),
        );
      });

      /** Renders a target that puts setpoint on a channel and fixes mode to "auto". */
      const renderFixedMode = async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string");
        const { target } = await createFormatTarget([setpoint, mode]);
        const { draft } = await renderWrite([
          {
            ...target,
            message: {
              ...target.message,
              bindings: [
                { type: "channel", field: setpoint.key, channel: 0, name: "" },
                {
                  type: "value",
                  field: mode.key,
                  value: { type: "string", value: "auto" },
                },
              ],
            },
          },
        ]);
        return { setpoint, mode, target, draft };
      };

      it("should offer to put a field on a channel when the last field on one leaves the message", async () => {
        const { setpoint, mode, target, draft } = await renderFixedMode();
        await fieldGroup(mode.name);
        await removeField(client, messageOf(target), setpoint);
        fireEvent.click(
          await screen.findByRole("treeitem", { name: /plant\/valve\/set/ }),
        );
        await screen.findByText("This message sends no field on a channel");
        fireEvent.click(screen.getByRole("button", { name: "Put mode on a channel" }));
        await waitFor(async () =>
          expect((await retrieveTargets(draft.key))[0]).toMatchObject({
            message: { bindings: [{ type: "channel", field: mode.key, channel: 0 }] },
          }),
        );
      });

      it("should keep a fixed value that stops suiting its kind, and say that the task cannot start", async () => {
        const { setpoint, mode, target, draft } = await renderFixedMode();
        await fieldGroup(mode.name);
        await retype(client, messageOf(target), mode, "float");
        await screen.findByText("Task cannot start");
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key, channel: 0 },
              { type: "value", field: mode.key, value: { value: "auto" } },
            ],
          },
        });
      });

      it("should let the user reset a fixed value that stops suiting its kind", async () => {
        const { setpoint, mode, target, draft } = await renderFixedMode();
        const group = await fieldGroup(mode.name);
        await retype(client, messageOf(target), mode, "float");
        await screen.findByText("Task cannot start");
        await group.findByText(
          "The type of this field changed, so its value no longer fits",
        );
        fireEvent.click(group.getByRole("button", { name: "Reset value" }));
        await waitFor(async () =>
          expect((await retrieveTargets(draft.key))[0]).toMatchObject({
            message: {
              bindings: [
                { type: "channel", field: setpoint.key, channel: 0 },
                { type: "value", field: mode.key, value: { type: "float" } },
              ],
            },
          }),
        );
        await waitFor(() => expect(screen.queryByText("Task cannot start")).toBeNull());
      });

      it("should say that the task cannot start when a field it does not send loses its default", async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string", { default: "auto" });
        const { ic, message, target } = await createFormatTarget([setpoint, mode]);
        const { draft } = await renderWrite([target]);
        await (await fieldGroup(mode.name)).findByText('Sends its default, "auto"');
        await client.icds.dispatch(
          ic.key,
          icd.set({
            path: ["messages", message.key, "payload", "fields", mode.key],
            value: { ...mode, default: undefined },
          }),
        );
        await screen.findByText("Task cannot start");
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: { bindings: [{ type: "channel", field: setpoint.key, channel: 0 }] },
        });
      });

      it("should keep a channel whose data type its field stops taking, and say that the task cannot start", async () => {
        const setpoint = createField("setpoint", "float");
        const count = createField("count", "integer");
        const [{ target }, cmd] = await Promise.all([
          createFormatTarget([setpoint, count]),
          client.channels.create({
            name: uniqueName("mqtt_cmd"),
            dataType: "int64",
            virtual: true,
          }),
        ]);
        const { draft } = await renderWrite([
          {
            ...target,
            message: {
              ...target.message,
              bindings: [
                { type: "channel", field: setpoint.key, channel: 0, name: "" },
                { type: "channel", field: count.key, channel: cmd.key, name: "" },
              ],
            },
          },
        ]);
        await (await fieldGroup(count.name)).findByDisplayValue(cmd.handle);
        await retype(client, messageOf(target), count, "string");
        await screen.findByText("Task cannot start");
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key, channel: 0 },
              { type: "channel", field: count.key, channel: cmd.key },
            ],
          },
        });
      });
    });

    it("should send the default of a field set to Default", async () => {
      const setpoint = createField("setpoint", "float");
      const mode = createField("mode", "string", { default: "auto" });
      const { target } = await createFormatTarget([setpoint, mode]);
      const { draft } = await renderWrite([
        {
          ...target,
          message: {
            ...target.message,
            bindings: [
              ...target.message.bindings,
              { type: "channel", field: mode.key, channel: 0, name: "" },
            ],
          },
        },
      ]);
      const modeGroup = await fieldGroup(mode.name);
      fireEvent.click(modeGroup.getByRole("button", { name: "Default" }));
      await modeGroup.findByText('Sends its default, "auto"');
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: { bindings: [{ type: "channel", field: setpoint.key }] },
        }),
      );
    });

    it("should keep the first field on a channel when every field has a default", async () => {
      const mode = createField("mode", "string", { default: "auto" });
      const open = createField("open", "boolean", { default: false });
      const { target } = await createFormatTarget([mode, open]);
      await renderWrite([target]);
      const group = await fieldGroup(mode.name);
      for (const name of ["Value", "Default"])
        expect(group.getByRole("button", { name }).getAttribute("aria-disabled")).toBe(
          "true",
        );
      expect(
        group.getByText("A message needs at least one field on a channel"),
      ).toBeTruthy();
      const openGroup = await fieldGroup(open.name);
      expect(
        openGroup.queryByText("A message needs at least one field on a channel"),
      ).toBeNull();
      expect(openGroup.getByText("Sends its default, False")).toBeTruthy();
    });

    const retrieveFields = async (ic: icd.ICD, message: icd.Message) => {
      const [retrieved] = await client.icds.retrieve([ic.key]);
      return ICD.jsonFields(retrieved.messages.find(({ key }) => key === message.key));
    };

    it("should add a field to the message in its ICD, with the focus on its name, then put it on a channel", async () => {
      const setpoint = createField("setpoint", "float");
      const { target, ic, message } = await createFormatTarget([setpoint]);
      const { draft } = await renderWrite([target]);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      const name = await screen.findByDisplayValue<HTMLInputElement>("Field 2");
      await waitFor(() => expect(document.activeElement).toBe(name));
      expect([name.selectionStart, name.selectionEnd]).toEqual([0, "Field 2".length]);
      screen.getByDisplayValue("/field_2");
      fireEvent.change(screen.getByPlaceholderText("Whole document"), {
        target: { value: "/limit" },
      });
      let added: icd.JSONField | undefined;
      await waitFor(async () => {
        added = (await retrieveFields(ic, message)).find((f) => f.pointer === "/limit");
        expect(added).toBeDefined();
      });
      await waitFor(async () =>
        expect((await retrieveTargets(draft.key))[0]).toMatchObject({
          message: {
            bindings: [
              { type: "channel", field: setpoint.key },
              { type: "channel", field: added?.key, channel: 0 },
            ],
          },
        }),
      );
    });

    it("should move the pointer of an added field when the field is renamed", async () => {
      const { target } = await createFormatTarget([createField("setpoint", "float")]);
      await renderWrite([target]);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      fireEvent.change(await screen.findByDisplayValue("Field 2"), {
        target: { value: "Valve Position" },
      });
      await screen.findByDisplayValue("/valve_position");
    });

    it("should move the pointer of an added field renamed after another item was selected", async () => {
      const { target } = await createFormatTarget([createField("setpoint", "float")]);
      await renderWrite([target]);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await screen.findByDisplayValue("Field 2");
      fireEvent.click(screen.getByRole("treeitem", { name: /^setpoint/ }));
      fireEvent.click(await screen.findByRole("treeitem", { name: /^Field 2/ }));
      fireEvent.change(await screen.findByDisplayValue("Field 2"), {
        target: { value: "position" },
      });
      await screen.findByDisplayValue("/position");
    });

    it("should keep the pointer of an added field once the user edits it", async () => {
      const { target } = await createFormatTarget([createField("setpoint", "float")]);
      await renderWrite([target]);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      fireEvent.change(await screen.findByDisplayValue("/field_2"), {
        target: { value: "/limit" },
      });
      fireEvent.change(screen.getByDisplayValue("Field 2"), {
        target: { value: "position" },
      });
      await screen.findByDisplayValue("position");
      screen.getByDisplayValue("/limit");
    });

    it("should keep the pointer of a field the message already had when it is renamed", async () => {
      const setpoint = createField("setpoint", "float");
      const { target } = await createFormatTarget([setpoint]);
      await renderWrite([target]);
      await fieldGroup(setpoint.name);
      fireEvent.change(screen.getByDisplayValue(setpoint.name), {
        target: { value: "position" },
      });
      await screen.findByDisplayValue("position");
      screen.getByDisplayValue("/setpoint");
    });

    it("should add a first field to a message with no fields", async () => {
      const { target } = await createFormatTarget([]);
      await renderWrite([target]);
      await screen.findByText("Message has no fields");
      expect(screen.getAllByText("Message", { exact: true })).toHaveLength(1);
      fireEvent.click(screen.getByRole("button", { name: "Add field" }));
      await screen.findByDisplayValue("Field 1");
      fireEvent.click(screen.getByRole("treeitem", { name: /plant\/valve\/set/ }));
      await screen.findByText("Publish");
      expect(screen.queryByText("Message has no fields")).toBeNull();
    });

    describe("the conversion of a number field", () => {
      const CONVERSION = "The task sends (value − offset) ÷ scale";

      it("should say how a command channel's value converts", async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string");
        const { target } = await createFormatTarget([setpoint, mode]);
        await renderWrite([target]);
        await fieldGroup(setpoint.name);
        expect(await screen.findByText(CONVERSION)).toBeTruthy();
        await fieldGroup(mode.name);
        await waitFor(() => expect(screen.queryByText(CONVERSION)).toBeNull());
      });

      it("should say nothing for a fixed value, which the task sends as typed", async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string");
        const { target } = await createFormatTarget([setpoint, mode]);
        await renderWrite([target]);
        const group = await fieldGroup(setpoint.name);
        await screen.findByText(CONVERSION);
        fireEvent.click(group.getByRole("button", { name: "Value" }));
        await waitFor(() => expect(screen.queryByText(CONVERSION)).toBeNull());
      });
    });

    it.each([
      [
        "timestamp",
        createField("time", "timestamp", { timeFormat: "unix_ms" }),
        { type: "now" },
        "Now",
      ],
      ["UUID", createField("station", "uuid"), { type: "random" }, "Random"],
    ] as const)(
      "should give an optional %s field the default that a send generates",
      async (_, field, generated, label) => {
        const { target, ic, message } = await createFormatTarget([
          createField("setpoint", "float"),
          field,
        ]);
        await renderWrite([target]);
        await fieldGroup(field.name);
        fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
        await waitFor(async () =>
          expect((await retrieveFields(ic, message))[1]).toMatchObject({
            default: generated,
          }),
        );
        expect(await screen.findByText(label)).toBeTruthy();
      },
    );

    it("should rename a field in its ICD from its pane", async () => {
      const setpoint = createField("setpoint", "float");
      const { target, ic, message } = await createFormatTarget([setpoint]);
      await renderWrite([target]);
      await fieldGroup(setpoint.name);
      fireEvent.change(screen.getByDisplayValue(setpoint.name), {
        target: { value: "target" },
      });
      await waitFor(async () =>
        expect((await retrieveFields(ic, message)).map(({ name }) => name)).toEqual([
          "target",
        ]),
      );
    });

    it("should open the editor at the message of the target", async () => {
      const { target, ic, message } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      const { store } = await renderWrite([target]);
      fireEvent.click(await screen.findByRole("button", { name: "Open in editor" }));
      expect(selectedIn(store, ic.key)).toEqual([message.key]);
      expect(focusedIn(store, ic.key)).toBeUndefined();
    });

    it("should name the ICD of the message and count the tasks that use it", async () => {
      const { target, ic } = await createFormatTarget([
        createField("setpoint", "float"),
      ]);
      // A name that ends in the type noun shows the noun once.
      const name = `${ic.name} ICD`;
      await client.icds.rename(ic.key, name);
      const { dev } = await renderWrite([target]);
      await screen.findByRole("button", { name: `${name} · Used by 1 task` });
      const other = await client.tasks.create(
        {
          ...ZERO_DRAFT,
          name: uniqueName("other"),
          config: createWriteConfig(dev.key, [target]),
        },
        MQTT.Task.WRITE_SCHEMAS,
      );
      const count = await screen.findByRole("button", {
        name: `${name} · Used by 2 tasks`,
      });
      await act(async () => {
        fireEvent.pointerEnter(count);
      });
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText(other.name);
    });

    it("should open the editor at the selected field", async () => {
      const setpoint = createField("setpoint", "float");
      const { target, ic, message } = await createFormatTarget([setpoint]);
      const { store } = await renderWrite([target]);
      await fieldGroup(setpoint.name);
      fireEvent.click(await screen.findByRole("button", { name: "Open in editor" }));
      expect(selectedIn(store, ic.key)).toEqual([message.key]);
      expect(focusedIn(store, ic.key)).toBe(setpoint.key);
    });
  });

  describe("picking targets in the add targets dialog", () => {
    const NODES = [{ group: "plant", edgeNode: "line1", devices: ["ovenA"] }];

    // A listen of plant/pump/set whose messages had /setpoint or /rpm and /mode.
    const listen = (setpoints: number, rpms: number) => ({
      topic: "plant/pump/set",
      payload: '{"rpm": 5, "mode": "auto"}',
      shapes: [
        {
          fields: [
            {
              pointer: "/setpoint",
              type: "number",
              kind: "float",
              sample: "1",
              enumLabels: [],
              optional: false,
            },
          ],
          present: "/setpoint",
          count: setpoints,
        },
        {
          fields: [
            {
              pointer: "/rpm",
              type: "number",
              kind: "float",
              sample: "5",
              enumLabels: [],
              optional: false,
            },
            {
              pointer: "/mode",
              type: "string",
              kind: "string",
              sample: '"auto"',
              enumLabels: [],
              optional: false,
            },
          ],
          present: "/rpm",
          count: rpms,
        },
      ],
      retained: true,
    });

    // Opens the dialog over a broker whose scan task answers the edge nodes, then the
    // tags of the first.
    const openOnTags = async (reply: { tags?: object[]; message?: string }) => {
      const { dev, draft } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [], truncated: false } });
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      await scanner.answer({ data: { nodes: NODES, tags: [] } });
      if (reply.message != null)
        await scanner.answer({ variant: "error", message: reply.message });
      else await scanner.answer({ data: { nodes: [], tags: reply.tags } });
      return { dialog, draft, scanner };
    };

    const TOPIC = {
      topic: "plant/valve/set",
      payload: '{"setpoint": 1, "mode": "auto"}',
      shapes: [
        {
          fields: [
            {
              pointer: "/setpoint",
              type: "number",
              kind: "float",
              sample: "1",
              enumLabels: [],
              optional: false,
            },
            {
              pointer: "/mode",
              type: "string",
              kind: "string",
              sample: '"auto"',
              enumLabels: [] as string[],
              optional: false,
            },
          ],
          count: 1,
        },
      ],
      retained: true,
    };

    // Opens the dialog over a broker whose scan task lists topic, and picks it.
    const openOnPickedTopic = async (
      targets: MQTT.Task.WriteTarget[] = [],
      topic: typeof TOPIC = TOPIC,
      options: RenderWriteOptions = {},
    ) => {
      const { dev, draft } = await renderWrite(targets, options);
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [topic], truncated: false } });
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick set" }));
      return { dialog, draft, dev };
    };

    const retrievePlainTarget = async (key: task.Key, topic: string) => {
      let found: MQTT.Task.WriteTarget | undefined;
      await waitFor(async () => {
        found = (await retrieveTargets(key)).find(
          (t) => t.type === "plain" && t.topic === topic,
        );
        expect(found).toBeDefined();
      });
      if (found?.type !== "plain")
        throw new Error(`expected a plain target of ${topic}`);
      return found;
    };

    it("should lead the topics with adding a topic by name, since command topics often do not show", async () => {
      const { dev } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [TOPIC], truncated: false } });
      const add = await dialog.findByRole("button", { name: "Add a topic by name" });
      const search = dialog.getByPlaceholderText("Search topics");
      expect(
        add.compareDocumentPosition(search) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(dialog.getByText("Command topics often do not show here.")).toBeTruthy();
    });

    it("should refuse to add a topic by name with no format when the user cannot update the ICD of the targets", async () => {
      const { ic, message, target } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const { draft } = await renderWrite([target], {
        as: await createICDReaderClient(client),
      });
      const dialog = await openAddTargets();
      const add = await dialog.findByRole("button", { name: "Add a topic by name" });
      expect(add.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(add, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      fireEvent.click(add);
      expect(await retrieveTargets(draft.key)).toHaveLength(1);
      const [saved] = await client.icds.retrieve([ic.key]);
      expect(saved.messages.map(({ key }) => key)).toEqual([message.key]);
    });

    it("should refuse to add a tag by name with a picked topic of no format when the user cannot update the ICD of the targets", async () => {
      const { ic, message, target } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const { dialog, draft } = await openOnPickedTopic(
        [target],
        { ...TOPIC, topic: "plant/pump/set" },
        { as: await createICDReaderClient(client) },
      );
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      const add = await dialog.findByRole("button", { name: "Add a tag by name" });
      expect(add.getAttribute("aria-disabled")).toBe("true");
      fireEvent.pointerOver(add, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        `New messages go to ${ic.name}, which you cannot edit`,
      );
      fireEvent.click(add);
      expect(await retrieveTargets(draft.key)).toHaveLength(1);
      const [saved] = await client.icds.retrieve([ic.key]);
      expect(saved.messages.map(({ key }) => key)).toEqual([message.key]);
    });

    it("should add a whole picked topic with a format from its messages, in an ICD named after the device", async () => {
      const { dialog, draft, dev } = await openOnPickedTopic();
      dialog.getByText("1 topic selected");
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, TOPIC.topic);
      const [ic] = await client.icds.retrieve([target.icd]);
      expect(ic).toMatchObject({
        name: dev.name,
        messages: [
          {
            key: target.message.message,
            name: TOPIC.topic,
            payload: {
              format: "json",
              fields: [
                { name: "setpoint", pointer: "/setpoint", type: "float" },
                { name: "mode", pointer: "/mode", type: "string" },
              ],
            },
          },
        ],
      });
      expect(target.message.bindings).toEqual(
        ICD.jsonFields(ic.messages[0]).map((f) => ({
          type: "channel",
          field: f.key,
          channel: 0,
          name: "",
        })),
      );
    });

    it("should keep a string field with enum labels a string, in the dialog and the target", async () => {
      const [setpoint, mode] = TOPIC.shapes[0].fields;
      const labeled = {
        ...TOPIC,
        shapes: [
          {
            ...TOPIC.shapes[0],
            fields: [setpoint, { ...mode, enumLabels: ["auto", "manual"] }],
          },
        ],
      };
      const { dialog, draft } = await openOnPickedTopic([], labeled);
      dialog.getByText("string");
      expect(dialog.queryByText("int64")).toBeNull();
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, TOPIC.topic);
      const [ic] = await client.icds.retrieve([target.icd]);
      expect(ICD.jsonFields(ic.messages[0])).toMatchObject([
        { pointer: "/setpoint", type: "float" },
        { pointer: "/mode", type: "string", enumValues: [] },
      ]);
    });

    it("should infer the format of a topic from the shape that the most messages had, and mark it", async () => {
      const topic = listen(1, 3);
      const { dev, draft } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [topic], truncated: false } });
      const note = await dialog.findByText("Used for the format");
      expect(titleOf(note)).toBe("Messages that have /rpm");
      expect(
        ["setpoint", "rpm", "mode"].map((n) => isDimmed(dialog.getByText(n))),
      ).toEqual([true, false, false]);
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick set" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, topic.topic);
      const [ic] = await client.icds.retrieve([target.icd]);
      expect(ICD.jsonFields(ic.messages[0])).toMatchObject([
        { name: "rpm", pointer: "/rpm", type: "float" },
        { name: "mode", pointer: "/mode", type: "string" },
      ]);
    });

    it("should infer the format of a picked topic from the last listen", async () => {
      const { dev, draft } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [listen(3, 1)], truncated: false } });
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick set" }));
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      await scanner.answer({ data: { topics: [listen(1, 3)], truncated: false } });
      await waitFor(() =>
        expect(titleOf(dialog.getByText("Used for the format"))).toBe(
          "Messages that have /rpm",
        ),
      );
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, "plant/pump/set");
      const [ic] = await client.icds.retrieve([target.icd]);
      expect(ICD.jsonFields(ic.messages[0]).map((f) => f.pointer)).toEqual([
        "/rpm",
        "/mode",
      ]);
    });

    it("should show the fields of each target that one pick adds", async () => {
      const { dev } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      const pump = { ...TOPIC, topic: "plant/pump/set" };
      await scanner.answer({ data: { topics: [TOPIC, pump], truncated: false } });
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Pick plant" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 2 targets" }));
      await waitFor(() =>
        expect(screen.getAllByRole("treeitem", { name: /^setpoint/ })).toHaveLength(2),
      );
    });

    it("should send the time of each write from an inferred timestamp field", async () => {
      const time = {
        pointer: "/time",
        type: "number",
        sample: "1700000000000",
        kind: "timestamp",
        timeFormat: "unix_ms",
        enumLabels: [],
        optional: false,
      };
      const [shape] = TOPIC.shapes;
      const { dialog, draft } = await openOnPickedTopic([], {
        ...TOPIC,
        shapes: [{ ...shape, fields: [...shape.fields, time] }],
      });
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, TOPIC.topic);
      const [ic] = await client.icds.retrieve([target.icd]);
      const fields = ICD.jsonFields(ic.messages[0]);
      expect(fields.at(-1)).toMatchObject({
        pointer: "/time",
        type: "timestamp",
        default: { type: "now" },
      });
      expect(target.message.bindings.map(({ field }) => field)).toEqual(
        fields.slice(0, -1).map(({ key }) => key),
      );
    });

    it("should turn off the add of a picked topic with no format when the user cannot update the ICD of the targets, and on once a format is picked", async () => {
      const { ic, message, target } = await createFormatTarget([
        createField("value", "float"),
      ]);
      const { dialog, draft } = await openOnPickedTopic(
        [target],
        { ...TOPIC, topic: "plant/pump/set" },
        { as: await createICDReaderClient(client) },
      );
      const add = () => dialog.getByRole("button", { name: "Add 1 target" });
      expect(add().getAttribute("aria-disabled")).toBe("true");
      await pickMessageFormat("Select message format", message.name, ic.name);
      await waitFor(() => expect(add().getAttribute("aria-disabled")).toBeNull());
      fireEvent.click(add());
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toHaveLength(2),
      );
    });

    it("should send the write time from a timestamp field with no default of a format picked in Add targets", async () => {
      const setpoint = createField("setpoint", "float");
      const time = createField("time", "timestamp", { timeFormat: "unix_ms" });
      const { ic, message } = await createFormat([setpoint, time]);
      const { dialog, draft } = await openOnPickedTopic();
      await pickMessageFormat("Select message format", message.name, ic.name);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            topic: TOPIC.topic,
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
            },
          },
        ]),
      );
      const [saved] = await client.icds.retrieve([ic.key]);
      expect(ICD.jsonFields(saved.messages[0])[1]).toMatchObject({
        key: time.key,
        default: { type: "now" },
      });
    });

    it("should send the picked message format over the one it would infer", async () => {
      const setpoint = createField("setpoint", "float");
      const { ic, message } = await createFormat([setpoint]);
      const { dialog, draft } = await openOnPickedTopic();
      await pickMessageFormat("Select message format", message.name, ic.name);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            type: "plain",
            topic: TOPIC.topic,
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
            },
          },
        ]),
      );
    });

    it("should send a picked text message format", async () => {
      const { level, message, ic } = await createTextFormat(client, "valve");
      const { dialog, draft } = await openOnPickedTopic();
      await pickMessageFormat("Select message format", message.name, ic.name);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            type: "plain",
            topic: TOPIC.topic,
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [{ type: "channel", field: level.key, channel: 0 }],
            },
          },
        ]),
      );
    });

    it("should add the inferred format to the ICD of the most targets, numbered when its name is taken", async () => {
      // The held message holds no field of the topic, so it does not fit the topic.
      const held = icd.messageZ.parse({
        name: TOPIC.topic,
        payload: { format: "json", fields: [createField("level", "float")] },
      });
      const ic = await client.icds.create({
        name: uniqueName("valve"),
        messages: [held],
      });
      const other = mqtt.plainWriteTargetZ.parse({
        type: "plain",
        key: "t1",
        topic: "plant/other/set",
        icd: ic.key,
        message: ICD.Write.create(held),
      });
      const { dialog, draft } = await openOnPickedTopic([other]);
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      const target = await retrievePlainTarget(draft.key, TOPIC.topic);
      expect(target.icd).toEqual(ic.key);
      await waitFor(async () => {
        const [retrieved] = await client.icds.retrieve([ic.key]);
        expect(retrieved.messages.map(({ key, name }) => ({ key, name }))).toEqual([
          { key: held.key, name: TOPIC.topic },
          { key: target.message.message, name: `${TOPIC.topic} 2` },
        ]);
      });
    });

    it("should show the fields of a topic with no boxes, and drop it through its own box", async () => {
      const { dialog } = await openOnPickedTopic();
      dialog.getByText("mode");
      expect(dialog.queryByRole("checkbox", { name: "Record mode" })).toBeNull();
      dialog.getByText("1 topic selected");
      fireEvent.click(dialog.getByRole("checkbox", { name: "Pick set" }));
      expect(dialog.queryByText("1 topic selected")).toBeNull();
    });

    it("should add a topic by name with an empty format named after it", async () => {
      const { draft } = await renderWrite();
      const dialog = await openAddTargets();
      fireEvent.change(dialog.getByPlaceholderText("Search topics"), {
        target: { value: "plant/new/set" },
      });
      fireEvent.click(
        await dialog.findByRole("button", { name: "Add “plant/new/set” as a topic" }),
      );
      await screen.findByText("Message has no fields");
      const target = await retrievePlainTarget(draft.key, "plant/new/set");
      expect(target.message.bindings).toEqual([]);
      const [ic] = await client.icds.retrieve([target.icd]);
      expect(ic.messages).toMatchObject([
        {
          key: target.message.message,
          name: "plant/new/set",
          payload: { format: "json", fields: [] },
        },
      ]);
    });

    it("should show a failed listen in place of the list, with no notification", async () => {
      let statuses: Status.NotificationSpec[] = [];
      await renderWrite([], { onStatuses: (s) => (statuses = s) });
      const dialog = await openAddTargets();
      await dialog.findByText(/Found no task where rack = \d+ and type = "mqtt_scan"/);
      expect(statuses).toHaveLength(0);
    });

    it("should add a picked tag as a target of its Sparkplug B type, once", async () => {
      const tags = [
        { device: "", name: "flow", dataType: "float", value: "1", supported: true },
      ];
      const { dialog, draft, scanner } = await openOnTags({ tags });
      fireEvent.click(await dialog.findByRole("checkbox", { name: "Record flow" }));
      fireEvent.click(dialog.getByRole("button", { name: "Add 1 target" }));
      await screen.findByText("Sparkplug B type");
      await waitFor(async () =>
        expect(await retrieveTargets(draft.key)).toMatchObject([
          {
            type: "sparkplug",
            group: "plant",
            edgeNode: "line1",
            device: "",
            tag: "flow",
            tagType: "float",
            command: { type: "none" },
          },
        ]),
      );
      const again = await openAddTargets();
      await scanner.answer({ data: { topics: [], truncated: false } });
      fireEvent.click(again.getByRole("button", { name: "Sparkplug B" }));
      await scanner.answer({ data: { nodes: NODES, tags: [] } });
      await scanner.answer({ data: { nodes: [], tags } });
      const flow = await again.findByRole<HTMLInputElement>("checkbox", {
        name: "Record flow",
      });
      expect(flow.disabled).toBe(true);
      expect(again.getByText("In task")).toBeTruthy();
    });

    it("should keep the tags of an edge node read while the broker is listened to again", async () => {
      const { dev } = await renderWrite();
      const scanner = await openScanner(client, dev.rack);
      const dialog = await openAddTargets();
      await scanner.answer({ data: { topics: [], truncated: false } });
      fireEvent.click(dialog.getByRole("button", { name: "Sparkplug B" }));
      const line2 = { group: "plant", edgeNode: "line2", devices: [] };
      await scanner.answer({ data: { nodes: [...NODES, line2], tags: [] } });
      await scanner.answer({ data: { nodes: [], tags: [] } });
      await dialog.findByText("0 tags");
      fireEvent.click(dialog.getByRole("button", { name: "Listen again" }));
      const listen = await scanner.next();
      fireEvent.click(dialog.getByText("line2"));
      const flow = {
        device: "",
        name: "flow",
        dataType: "float",
        value: "1",
        supported: true,
      };
      await scanner.answer({ data: { nodes: [], tags: [flow] } });
      await dialog.findByRole("checkbox", { name: "Record flow" });
      const line3 = { group: "plant", edgeNode: "line3", devices: [] };
      await scanner.reply(listen, {
        data: { nodes: [...NODES, line2, line3], tags: [] },
      });
      await dialog.findByText("line3");
      dialog.getByRole("checkbox", { name: "Record flow" });
      expect(dialog.queryByText("0 tags")).toBeNull();
    });

    it("should list the tags of an edge node under their devices and lock an unsupported one", async () => {
      const tags = [
        {
          device: "",
          name: "Node Control/Rebirth",
          dataType: "boolean",
          value: "false",
        },
        { device: "ovenA", name: "zoneTemp", dataType: "double", value: "21.5" },
        { device: "ovenA", name: "recipe", dataType: "DataSet", value: "" },
      ].map((t) => ({ ...t, supported: t.dataType !== "DataSet" }));
      const { dialog } = await openOnTags({ tags });
      const zoneTemp = await dialog.findByRole<HTMLInputElement>("checkbox", {
        name: "Record zoneTemp",
      });
      expect(zoneTemp.disabled).toBe(false);
      expect(dialog.getByText("Edge node")).toBeTruthy();
      expect(dialog.getByText("ovenA")).toBeTruthy();
      const recipe = dialog.getByRole<HTMLInputElement>("checkbox", {
        name: "Record recipe",
      });
      expect(recipe.disabled).toBe(true);
      expect(dialog.getByText("Not supported")).toBeTruthy();
    });

    it("should keep the edge nodes when one does not answer", async () => {
      const message = "edge node plant/line1 did not answer the rebirth request";
      const { dialog } = await openOnTags({ message });
      await dialog.findByText(message);
      expect(dialog.getByText("line1")).toBeTruthy();
    });

    describe("sending a held message", () => {
      // The task holds plant/valve/set, so the dialog lists another topic.
      const PUMP = { ...TOPIC, topic: "plant/pump/set" };
      const MESSAGE_SELECT = { name: /^Message of / };
      const findMessageSelect = async () =>
        await screen.findByRole("button", MESSAGE_SELECT);
      const addOf = (dialog: ReturnType<typeof within>) =>
        dialog.getByRole("button", { name: "Add 1 target" });

      it("should send the held message that fits a topic, with a channel on each field", async () => {
        const setpoint = createField("setpoint", "float");
        const mode = createField("mode", "string");
        const { ic, message, target } = await createFormatTarget([setpoint, mode]);
        const { dialog, draft } = await openOnPickedTopic([target], PUMP);
        expect((await findMessageSelect()).textContent).toBe(
          `${message.name} of ${ic.name}`,
        );
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect(added).toMatchObject({ icd: ic.key, message: { message: message.key } });
        expect(added.message.bindings).toEqual([
          { type: "channel", field: setpoint.key, channel: 0, name: "" },
          { type: "channel", field: mode.key, channel: 0, name: "" },
        ]);
        const [saved] = await client.icds.retrieve([ic.key]);
        expect(saved.messages).toHaveLength(1);
      });

      it("should append the fields that a held message lacks, with the zero of each type as its default", async () => {
        const setpoint = createField("setpoint", "float");
        const { ic, message, target } = await createFormatTarget([setpoint]);
        const { dialog, draft } = await openOnPickedTopic([target], PUMP);
        await dialog.findByText(`Adds to ${message.name}`);
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        const saved = await waitFor(async () => {
          const [next] = await client.icds.retrieve([ic.key]);
          expect(ICD.jsonFields(next.messages[0])).toHaveLength(2);
          return next;
        });
        const fields = ICD.jsonFields(saved.messages[0]);
        expect(fields).toMatchObject([
          { key: setpoint.key },
          { pointer: "/mode", type: "string", default: "" },
        ]);
        expect(added.message.message).toBe(message.key);
        expect(added.message.bindings).toEqual([
          { type: "channel", field: setpoint.key, channel: 0, name: "" },
          { type: "channel", field: fields[1].key, channel: 0, name: "" },
        ]);
        const [first] = await retrieveTargets(draft.key);
        expect(first).toMatchObject({ message: { bindings: target.message.bindings } });
      });

      it("should append no field inside a held JSON field", async () => {
        const setpoint = createField("setpoint", "float");
        const status = createField("status", "json");
        const { ic, message, target } = await createFormatTarget([setpoint, status]);
        const [shape] = PUMP.shapes;
        const code = { ...shape.fields[0], pointer: "/status/code" };
        const { dialog, draft } = await openOnPickedTopic([target], {
          ...PUMP,
          shapes: [{ ...shape, fields: [shape.fields[0], code] }],
        });
        await findMessageSelect();
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect(added.message.message).toBe(message.key);
        const [saved] = await client.icds.retrieve([ic.key]);
        expect(ICD.jsonFields(saved.messages[0]).map(({ key }) => key)).toEqual([
          setpoint.key,
          status.key,
        ]);
      });

      it("should send the write time from a held timestamp field with no default", async () => {
        const setpoint = createField("setpoint", "float");
        const time = createField("time", "timestamp", { timeFormat: "unix_ms" });
        const { ic, message, target } = await createFormatTarget([setpoint, time]);
        const inferred = {
          pointer: "/time",
          type: "number",
          sample: "1700000000000",
          kind: "timestamp",
          timeFormat: "unix_ms",
          enumLabels: [],
          optional: false,
        };
        const [shape] = PUMP.shapes;
        const { dialog, draft } = await openOnPickedTopic([target], {
          ...PUMP,
          shapes: [{ ...shape, fields: [shape.fields[0], inferred] }],
        });
        await dialog.findByText("Sends the write time");
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect(added.message).toMatchObject({
          message: message.key,
          bindings: [{ type: "channel", field: setpoint.key, channel: 0 }],
        });
        await waitFor(async () => {
          const [saved] = await client.icds.retrieve([ic.key]);
          expect(ICD.jsonFields(saved.messages[0])[1]).toMatchObject({
            key: time.key,
            default: { type: "now" },
          });
        });
      });

      it("should offer no held message that lacks a field to a user who cannot update its ICD", async () => {
        const { ic, target } = await createFormatTarget([
          createField("setpoint", "float"),
        ]);
        const { dialog } = await openOnPickedTopic([target], PUMP, {
          as: await createICDReaderClient(client),
        });
        // The add waits on the access of the ICD, so its reason settles the pane.
        fireEvent.pointerOver(addOf(dialog), { pointerType: "mouse" });
        expect((await screen.findByRole("tooltip")).textContent).toBe(
          `New messages go to ${ic.name}, which you cannot edit`,
        );
        expect(screen.queryByRole("button", MESSAGE_SELECT)).toBeNull();
        expect(dialog.queryByText(/^Adds to /)).toBeNull();
      });

      it("should keep the add on for a held message that fits, and turn it off for Create message, when the user cannot update its ICD", async () => {
        const { ic, target } = await createFormatTarget([
          createField("setpoint", "float"),
          createField("mode", "string"),
        ]);
        const { dialog } = await openOnPickedTopic([target], PUMP, {
          as: await createICDReaderClient(client),
        });
        await findMessageSelect();
        expect(addOf(dialog).getAttribute("aria-disabled")).toBeNull();
        await pickMessage(MESSAGE_SELECT.name, "Create message");
        await waitFor(() =>
          expect(addOf(dialog).getAttribute("aria-disabled")).toBe("true"),
        );
        fireEvent.pointerOver(addOf(dialog), { pointerType: "mouse" });
        expect((await screen.findByRole("tooltip")).textContent).toBe(
          `New messages go to ${ic.name}, which you cannot edit`,
        );
      });

      it("should make a new message for a topic when the user picks Create message", async () => {
        const { ic, message, target } = await createFormatTarget([
          createField("setpoint", "float"),
          createField("mode", "string"),
        ]);
        const { dialog, draft } = await openOnPickedTopic([target], PUMP);
        await pickMessage(MESSAGE_SELECT.name, "Create message");
        await waitFor(() =>
          expect(screen.getByRole("button", MESSAGE_SELECT).textContent).toBe(
            "New message",
          ),
        );
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect(added.icd).toBe(ic.key);
        expect(added.message.message).not.toBe(message.key);
        await waitFor(async () => {
          const [saved] = await client.icds.retrieve([ic.key]);
          expect(saved.messages.map(({ name }) => name)).toEqual([
            message.name,
            PUMP.topic,
          ]);
        });
      });

      it("should make a new message for a topic that two held messages fit equally", async () => {
        const { ic, message, target } = await createFormatTarget([
          createField("setpoint", "float"),
          createField("mode", "string"),
        ]);
        const twin = icd.messageZ.parse({
          name: uniqueName("twin"),
          payload: {
            format: "json",
            fields: [createField("setpoint", "float"), createField("mode", "string")],
          },
        });
        await client.icds.dispatch(
          ic.key,
          icd.insert({ path: ["messages"], value: twin, after: message.key }),
        );
        const { dialog, draft } = await openOnPickedTopic([target], PUMP);
        await dialog.findByText("Fits 2 messages");
        expect(screen.getByRole("button", MESSAGE_SELECT).textContent).toBe(
          "New message",
        );
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect([message.key, twin.key]).not.toContain(added.message.message);
      });

      it("should send the picked message format over a held message that fits", async () => {
        const { target } = await createFormatTarget([
          createField("setpoint", "float"),
          createField("mode", "string"),
        ]);
        const { ic, message } = await createFormat([createField("setpoint", "float")]);
        const { dialog, draft } = await openOnPickedTopic([target], PUMP);
        await findMessageSelect();
        await pickMessageFormat("Select message format", message.name, ic.name);
        await waitFor(() =>
          expect(screen.queryByRole("button", MESSAGE_SELECT)).toBeNull(),
        );
        fireEvent.click(addOf(dialog));
        const added = await retrievePlainTarget(draft.key, PUMP.topic);
        expect(added).toMatchObject({ icd: ic.key, message: { message: message.key } });
      });
    });
  });

  describe("deploying against a live Core", () => {
    it("should put the deploy errors of a tag on its fields", async () => {
      const { container } = await renderWrite([
        createTagTarget("s1", "", { device: "oven#1" }),
      ]);
      await screen.findByText("Edge node");
      await clickDeploy(container);
      await screen.findByText("Device must not hold /, +, or #");
      expect(screen.getByText("Tag is required")).toBeTruthy();
    });

    it("should create a command channel of the type of each tag", async () => {
      const { container, dev, draft } = await renderWrite([
        createTagTarget("s1", "zone 1/setpoint", {
          device: "ovenA",
          tagType: "float",
        }),
        createTagTarget("s2", "running", { tagType: "boolean" }),
        createTagTarget("s3", "mode", { tagType: "string" }),
        createTagTarget("s4", "started", { tagType: "date_time" }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.WRITE_SCHEMAS,
      );
      const keys = created.config.targets.map((t) =>
        t.type === "sparkplug" && t.command.type === "channel" ? t.command.channel : 0,
      );
      const channels = await client.channels.retrieve(keys);
      expect(channels.map((ch) => ch.dataType.toString())).toEqual([
        "float32",
        "uint8",
        "string",
        "timestamp",
      ]);
      const cmdName = `${dev.name}_plant_line1_ovenA_zone_1_setpoint_cmd`;
      expect(channels[0].handle).toBe(handleOf(cmdName));
      expect(channels[2].virtual).toBe(true);
    });

    it("should give the command channel the name of the target", async () => {
      const name = uniqueName("oven_setpoint_cmd");
      const { container, draft } = await renderWrite([
        createTagTarget("s1", "setpoint", { command: { type: "create", name } }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.WRITE_SCHEMAS,
      );
      const [target] = created.config.targets;
      if (target.type !== "sparkplug") throw new Error("expected a Sparkplug B target");
      if (target.command.type !== "channel") throw new Error("expected a channel");
      const cmdCh = await client.channels.retrieve(target.command.channel);
      expect(cmdCh.handle).toBe(name);
    });

    it("should put the deploy errors on the fields they belong to", async () => {
      const { container } = await renderWrite([
        await createPlainTarget("t1", "plant/#"),
      ]);
      await screen.findByText("Publish");
      await clickDeploy(container);
      await screen.findByText("Topic must not hold the wildcards + or #");
    });

    it("should create a command channel for each binding that needs one", async () => {
      const message = icd.messageZ.parse({
        name: "Command",
        payload: {
          format: "json",
          fields: [
            { name: "value", pointer: "/value", type: "float" },
            { name: "open", pointer: "/open", type: "boolean" },
            { name: "unit", pointer: "/unit", type: "string" },
          ],
        },
      });
      if (message.payload.format !== "json") throw new Error("expected a JSON message");
      const [value, open, unit] = message.payload.fields;
      const ic = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const topic = "plant/valve/set";
      const { container, dev, draft } = await renderWrite([
        mqtt.plainWriteTargetZ.parse({
          type: "plain",
          key: "t1",
          topic,
          icd: ic.key,
          message: {
            message: message.key,
            bindings: [
              { type: "channel", field: value.key, dataType: "int32" },
              { type: "channel", field: open.key },
              {
                type: "value",
                field: unit.key,
                value: { type: "string", value: "degC" },
              },
            ],
          },
        }),
      ]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.WRITE_SCHEMAS,
      );
      const [target] = created.config.targets;
      if (target.type !== "plain") throw new Error("expected a plain target");
      const [valueCmd, openCmd, unitFixed] = target.message.bindings;
      expect(unitFixed).toEqual({
        type: "value",
        field: unit.key,
        value: { type: "string", value: "degC" },
      });
      if (valueCmd.type !== "channel" || openCmd.type !== "channel")
        throw new Error("expected channel bindings");
      const keys = [valueCmd.channel, openCmd.channel];
      const channels = await client.channels.retrieve(keys);
      expect(channels.map((ch) => ch.dataType.toString())).toEqual(["int32", "uint8"]);
      const prefix = `${dev.name}_plant_valve_set`;
      expect(channels.map(({ handle }) => handle)).toEqual([
        `${prefix}_value_cmd`,
        `${prefix}_open_cmd`,
      ]);
    });

    it("should refuse the integer command channel of a field that gained a scale, and keep its type", async () => {
      const message = icd.messageZ.parse({
        name: "Command",
        payload: {
          format: "json",
          fields: [{ name: "count", pointer: "/count", type: "integer" }],
        },
      });
      if (message.payload.format !== "json") throw new Error("expected a JSON message");
      const [count] = message.payload.fields;
      const ic = await client.icds.create({
        name: uniqueName("format"),
        messages: [message],
      });
      const dev = await createBroker(client);
      const name = `${dev.name}_plant_valve_set_count_cmd`;
      const [old] = await client.channels.create([
        {
          name,
          dataType: "int64",
        },
      ]);
      const draft = await createDraft(
        client,
        createWriteConfig(dev.key, [
          mqtt.plainWriteTargetZ.parse({
            type: "plain",
            key: "t1",
            topic: "plant/valve/set",
            icd: ic.key,
            message: {
              message: message.key,
              bindings: [
                {
                  type: "channel",
                  field: count.key,
                  channel: old.key,
                  dataType: "int64",
                },
              ],
            },
          }),
        ]),
      );
      await client.icds.dispatch(
        ic.key,
        icd.set({
          path: ["messages", message.key, "payload", "fields", count.key, "scale"],
          value: 0.5,
        }),
      );
      const { container } = await renderTaskFormTab(
        MQTT.Task.FORMS[MQTT.Task.WRITE_TYPE],
        { client, taskKey: draft.key },
      );
      fireEvent.click(await screen.findByRole("treeitem", { name: /^count/ }));
      await clickFailedDeploy(container);
      await screen.findAllByText(
        new RegExp(
          `channel ${name} holds int64, but field count of message .+ needs float64`,
          "i",
        ),
      );
      const core = createTestClient();
      onTestFinished(async () => await core.close());
      const kept = await core.channels.retrieve(old.key);
      expect(kept.dataType.toString()).toBe("int64");
    });

    it("should deploy a plain target as it is stored", async () => {
      const plain = await createPlainTarget("t1", "plant/valve/set");
      const { container, draft } = await renderWrite([plain]);
      const created = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        MQTT.Task.WRITE_SCHEMAS,
      );
      expect(created.config.targets).toMatchObject([
        { topic: plain.topic, icd: plain.icd, message: plain.message },
      ]);
    });
  });
});
