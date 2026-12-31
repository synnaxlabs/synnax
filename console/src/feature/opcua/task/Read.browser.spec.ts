// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { Text } from "@synnaxlabs/lyra/text";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, Fragment } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { OPCUA } from "@/feature/opcua";
import {
  createMember,
  createOPCServer,
  createScannedDevice,
  createVariableNode,
  dragNode,
  ServerBrowser,
} from "@/feature/opcua/testutil";
import {
  createScale,
  expectRawChannel,
  pickScale,
  saveRawReading,
} from "@/platform/scale/testutil";
import { Task } from "@/platform/task";
import {
  answerCommand,
  answerNextCommand,
  awaitCommand,
  awaitEditableForm,
  awaitTare,
  clickFailedDeploy,
  commitFieldInput,
  deployAndAwaitTask,
  pickChannel,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  reportTaskStopped,
  START_FAILURE,
} from "@/platform/task/testutil";
import {
  awaitTextEditing,
  captureBrowserDownloads,
  commitTextEdit,
  expectFieldStatus,
  fakePickedFile,
  findDialogTriggerByText,
  findIconButton,
  getBySelector,
  getLabeledInput,
  interceptFilePicker,
  pickOption,
} from "@/testutil";

const client = createTestClient();

await preloadForms(OPCUA.Task.FORMS);

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderRead = async (options: RenderTaskFormTabOptions = {}) => {
  const rendered = await renderTaskFormTab(
    OPCUA.Task.FORMS[OPCUA.Task.READ_TYPE],
    options,
  );
  await awaitEditableForm();
  return rendered;
};

interface CreateReadChannelOverrides extends Partial<OPCUA.Task.ReadChannel> {}

const createReadChannel = (
  overrides: CreateReadChannelOverrides = {},
): OPCUA.Task.ReadChannel => {
  // Underscore-free so the device-properties record keys survive the server's
  // snake-to-camel decode untouched.
  const nodeName = uniqueName("node").replace(/_/g, "");
  return {
    key: `ns=1;s=${nodeName}`,
    nodeId: `ns=1;s=${nodeName}`,
    nodeName,
    channel: 0,
    disabled: false,
    dataType: "float32",
    name: "",
    field: "",
    ...overrides,
  };
};

const createReadConfig = (
  device: string,
  channels: OPCUA.Task.ReadChannel[],
): z.infer<OPCUA.Task.ReadSchemas["config"]> => ({
  ...OPCUA.Task.READ_SCHEMAS.config.parse({}),
  device,
  channels,
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<OPCUA.Task.ReadSchemas> = {
  name: "OPC UA read task",
  type: OPCUA.Task.READ_TYPE,
  config: OPCUA.Task.READ_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<OPCUA.Task.ReadSchemas["config"]>,
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, OPCUA.Task.READ_SCHEMAS, {
    renameIfTaken: true,
  });

const retrieveConfig = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: OPCUA.Task.READ_SCHEMAS })).config;

const retrieveChannels = async (key: string) => (await retrieveConfig(key)).channels;

const toTimeNode = ({ nodeId, nodeName, field }: OPCUA.Task.ReadChannel) => ({
  nodeId,
  nodeName,
  field,
});

const createFolder = (): OPCUA.Device.ScannedNode => {
  const name = uniqueName("Line").replace(/_/g, "");
  return {
    key: `ns=1;s=${name}`,
    nodeId: `ns=1;s=${name}`,
    name,
    nodeClass: "Object",
    dataType: "",
    isArray: false,
    field: "",
  };
};

// Renders a draft whose device sits on a running rack, with a browser that lists only
// the node.
const renderWithNode = async (
  node: OPCUA.Device.ScannedNode,
  channels: OPCUA.Task.ReadChannel[],
) => {
  const { scan, device } = await createScannedDevice(client);
  const draft = await createDraft(client, createReadConfig(device.key, channels));
  const root = await answerNextCommand(client, scan, {
    type: OPCUA.Device.BROWSE_COMMAND_TYPE,
    data: { channels: [node] },
  });
  const statuses: Status.NotificationSpec[] = [];
  await renderRead({
    client,
    taskKey: draft.key,
    onStatuses: (next) => statuses.splice(0, statuses.length, ...next),
  });
  await root.answered;
  return { scan, draft, statuses, device };
};

const importCSV = async (rows: string[]) => {
  const picker = interceptFilePicker();
  fireEvent.click(
    await screen.findByRole("button", { name: "Import channels from CSV" }),
  );
  picker.selectFiles([fakePickedFile("channels.csv", rows.join("\n"))]);
};

describe("Read", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should offer the server select when a typed server exists", async () => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opc_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    // A draft with no server leaves the device out, as the create hook does.
    const draft = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: OPCUA.Task.READ_SCHEMAS.config.parse({}),
      },
      undefined,
      { renameIfTaken: true },
    );
    await renderTaskFormTab(OPCUA.Task.FORMS[OPCUA.Task.READ_TYPE], {
      client,
      taskKey: draft.key,
    });
    expect(await screen.findByText("No device selected")).toBeTruthy();
  });

  it("should keep the width of the time field for a long node name", async () => {
    const { device } = await createScannedDevice(client);
    const widthOf = async (time?: OPCUA.Task.ReadChannel) => {
      const config = createReadConfig(device.key, [createReadChannel()]);
      const draft = await createDraft(
        client,
        time == null ? config : { ...config, time: toTimeNode(time) },
      );
      const rendered = await renderRead({ client, taskKey: draft.key });
      await screen.findByText(time == null ? "Driver clock" : time.nodeName);
      const field = rendered.container.querySelector(".console-opc-time-field");
      const { width } = field!.getBoundingClientRect();
      rendered.unmount();
      return width;
    };
    const clock = await widthOf();
    const long = createReadChannel({ dataType: "timestamp" });
    long.nodeName = `${long.nodeName}${"LongNodeName".repeat(12)}`;
    expect(await widthOf(long)).toBe(clock);
  });

  it("should save the scale of a number node, and offer none for a string", async () => {
    const s = await createScale(client);
    const dev = await createOPCServer(client);
    const draft = await createDraft(
      client,
      createReadConfig(dev.key, [
        createReadChannel(),
        createReadChannel({ dataType: "string" }),
      ]),
    );
    await renderRead({ client, taskKey: draft.key });
    // Only the input that reads a number offers a scale.
    const toggle = await screen.findByRole("button", { name: "Scaling: No scale" });
    fireEvent.click(toggle);
    await pickScale(s.name);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: OPCUA.Task.READ_SCHEMAS,
      });
      expect(config.channels[0].scale).toBe(s.key);
    });
    expect(toggle.getAttribute("aria-label")).toBe(`Scaling: ${s.name}`);
    expect(screen.getAllByRole("region", { name: "Scaling" })).toHaveLength(1);
    fireEvent.click(toggle);
    expect(screen.queryByRole("region", { name: "Scaling" })).toBeNull();
  });

  it("should save the raw readings of a node beside its values", async () => {
    const dev = await createOPCServer(client);
    const config = createReadConfig(dev.key, [createReadChannel()]);
    const draft = await createDraft(client, config);
    const { container } = await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    await saveRawReading();
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    await expectRawChannel(client, deployed.config.channels[0]);
  });

  it("should keep the width of the server browser when a scale opens", async () => {
    // A table of points is the widest curve.
    const breakpoints = [0, 1].map((v) => ({ raw: v, scaled: v }));
    const s = await createScale(client, { curve: { type: "table", breakpoints } });
    const dev = await createOPCServer(client);
    const channels = [createReadChannel({ scale: s.key })];
    const draft = await createDraft(client, createReadConfig(dev.key, channels));
    const { container } = await renderRead({ client, taskKey: draft.key });
    const browser = getBySelector(container, ".console-opc-browser");
    const { width } = browser.getBoundingClientRect();
    expect(width).toBeGreaterThan(0);
    fireEvent.click(await screen.findByRole("button", { name: `Scaling: ${s.name}` }));
    await screen.findByRole("region", { name: "Scaling" });
    await screen.findByRole("button", { name: "Remove point 1" });
    expect(browser.getBoundingClientRect().width).toBe(width);
  });

  it("should show the error of the array size under it", async () => {
    const { device } = await createScannedDevice(client);
    const config = createReadConfig(device.key, [createReadChannel()]);
    const draft = await createDraft(client, {
      ...config,
      sampling: { type: "array", size: 5 },
    });
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText("Array size");
    commitFieldInput(getLabeledInput("Array size"), "0");
    await expectFieldStatus("Array size", "error", "Must be at least 1");
  });

  it("should tare a float channel from its button while the task runs", async () => {
    const dev = await createOPCServer(client);
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const draft = await createDraft(
      client,
      createReadConfig(dev.key, [createReadChannel({ channel: float.key })]),
    );
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should create channels", async () => {
    const dev = await createOPCServer(client);
    const chA = createReadChannel();
    const chB = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [chA, chB]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${chA.nodeName} ${chA.nodeId}`);
    await screen.findByText(`${chB.nodeName} ${chB.nodeId}`);

    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(created.rack).toBe(dev.rack);
    const { config } = created;
    expect(config.channels).toHaveLength(2);
    config.channels.forEach(({ channel }) => expect(channel).not.toBe(0));

    for (const ch of config.channels) {
      const created = await client.channels.retrieve(ch.channel);
      expect(created.dataType.toString()).toBe("float32");
    }
  });

  it("should create a channel that keeps the fraction of a scaled integer", async () => {
    const s = await createScale(client);
    const dev = await createOPCServer(client);
    const channels = [
      createReadChannel({ dataType: "int16", scale: s.key }),
      createReadChannel({ dataType: "int16" }),
    ];
    const draft = await createDraft(client, createReadConfig(dev.key, channels));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${channels[1].nodeName} ${channels[1].nodeId}`);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    const types = await Promise.all(
      config.channels.map(async ({ channel }) =>
        (await client.channels.retrieve(channel)).dataType.toString(),
      ),
    );
    expect(types).toEqual(["float64", "int16"]);
  });

  it("should create a channel for each structure field on deploy", async () => {
    const dev = await createOPCServer(client);
    // An underscore and a capital pin that the device keeps the case of each field.
    const motor = uniqueName("motor");
    const nodeId = `ns=1;s=${motor}`;
    const speed = createReadChannel({
      key: `${nodeId}/motor_speed`,
      nodeId,
      field: "motor_speed",
      nodeName: `${motor}.motor_speed`,
    });
    const y = createReadChannel({
      key: `${nodeId}/Position.Y`,
      nodeId,
      field: "Position.Y",
      nodeName: `${motor}.Position.Y`,
    });
    const draft = await createDraft(client, createReadConfig(dev.key, [speed, y]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${y.nodeName} ${y.nodeId}`);

    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels.map(({ field }) => field)).toEqual([
      "motor_speed",
      "Position.Y",
    ]);
    const created = await client.channels.retrieve(
      config.channels.map(({ channel }) => channel),
    );
    expect(created.map(({ name }) => name).sort()).toEqual([
      `${motor}_Position_Y`,
      `${motor}_motor_speed`,
    ]);
  });

  it("should read into the channel that the user picks", async () => {
    const picked = await client.channels.create({
      name: uniqueName("opcua_pick"),
      dataType: "float32",
    });
    const dev = await createOPCServer(client);
    const draft = await createDraft(
      client,
      createReadConfig(dev.key, [createReadChannel()]),
    );
    const { container } = await renderRead({ client, taskKey: draft.key });
    await pickChannel(
      await screen.findByRole("button", { name: "Channel" }),
      picked.name,
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(picked.key);
  });

  it("should mark the name of a channel until a deploy accepts it", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel({ nodeName: "" });
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    const rename = async (name: string) => {
      const id = Task.getChannelNameID(ch.key);
      act(() => Text.edit(id));
      const el = await awaitTextEditing(id);
      act(() => commitTextEdit(el, name));
    };
    const expectRefused = async (shown: string, reason: RegExp) => {
      await clickFailedDeploy(container);
      fireEvent.pointerOver(screen.getByText(shown), { pointerType: "mouse" });
      expect(await screen.findByText(reason)).toBeTruthy();
    };
    await screen.findByText("New channel");
    await expectRefused("New channel", /enter a name for the channel of node/i);
    await rename("tank..level");
    await expectRefused("level", /a folder in 'tank\.\.' has no name/i);
    const name = uniqueName("tank");
    // A name alone keeps the folder, so a full path replaces the refused one.
    await rename(`plant.${name}`);
    await deployAndAwaitTask(client, container, draft.key);
    const [{ channel: key }] = await retrieveChannels(draft.key);
    expect((await client.channels.retrieve(key)).name).toBe(name);
  });

  it("should show the names of the channels it creates on deploy", async () => {
    const dev = await createOPCServer(client);
    const motor = uniqueName("motor").replace(/_/g, "");
    const nodeId = `ns=1;s=Structures.${motor}`;
    const plain = createReadChannel({ key: nodeId, nodeId, nodeName: motor });
    const x = createReadChannel({
      key: JSON.stringify([nodeId, "Position.X"]),
      nodeId,
      field: "Position.X",
      nodeName: `${motor}.Position.X`,
    });
    const draft = await createDraft(client, createReadConfig(dev.key, [plain, x]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${x.nodeName} ${x.nodeId}`);
    await deployAndAwaitTask(client, container, draft.key, OPCUA.Task.READ_SCHEMAS);
    await screen.findByText(motor);
    await screen.findByText(`${motor}_Position_X`);
  });

  it("should warn at a node that two channels read, and still deploy", async () => {
    const dev = await createOPCServer(client);
    const first = createReadChannel();
    // Two channels can never share a name, even on one node.
    const second = createReadChannel({
      nodeId: first.nodeId,
      nodeName: first.nodeName,
      name: uniqueName("second"),
    });
    const draft = await createDraft(client, createReadConfig(dev.key, [first, second]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await deployAndAwaitTask(client, container, draft.key);
    const rows = await screen.findAllByRole("option");
    expect(rows).toHaveLength(2);
    fireEvent.pointerOver(within(rows[1]).getByText(new RegExp(first.nodeId)), {
      pointerType: "mouse",
    });
    expect(
      await screen.findByText(
        "This node ID has already been used elsewhere in the configuration",
      ),
    ).toBeTruthy();
  });

  it("should leave an error on a node to its item on Start", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel({ field: "x" });
    const draft = await createDraft(client, {
      ...createReadConfig(dev.key, [ch]),
      sampling: { type: "array", size: 1 },
    });
    const onStatuses = vi.fn();
    const { container } = await renderRead({ client, taskKey: draft.key, onStatuses });
    await clickFailedDeploy(container);
    const [row] = screen.getAllByRole("option");
    fireEvent.pointerOver(within(row).getByText(`${ch.nodeName} ${ch.nodeId}`), {
      pointerType: "mouse",
    });
    expect(
      await screen.findByText("Array sampling cannot read structure fields"),
    ).toBeTruthy();
    expect(onStatuses.mock.calls.flat(2)).not.toContainEqual(START_FAILURE);
  });

  it("should time the task by the node used as time and keep its channels on redeploy", async () => {
    const dev = await createOPCServer(client);
    const ts = createReadChannel({ dataType: "timestamp" });
    const data = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ts, data]));
    const first = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${ts.nodeName} ${ts.nodeId}`);
    expect(screen.getByText("Driver clock")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Use as time" }));
    await screen.findByText(ts.nodeName);
    expect(screen.queryByText("Driver clock")).toBeNull();
    await waitFor(async () => {
      const config = await retrieveConfig(draft.key);
      expect(config.time).toEqual(toTimeNode(ts));
      expect(config.channels).toEqual([data]);
    });
    const deployed = await deployAndAwaitTask(
      client,
      first.container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(deployed.config.channels[0].channel).not.toBe(0);
    await reportTaskStopped(client, deployed.payload);
    first.unmount();

    const second = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(ts.nodeName);
    const redeployed = await deployAndAwaitTask(
      client,
      second.container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(redeployed.config.time).toEqual(toTimeNode(ts));
    expect(redeployed.config.channels).toEqual(deployed.config.channels);
  });

  it("should put the time node back in the list when it is replaced or moved", async () => {
    const dev = await createOPCServer(client);
    const first = createReadChannel({ dataType: "timestamp" });
    const data = createReadChannel();
    const second = createReadChannel({ dataType: "timestamp" });
    const draft = await createDraft(
      client,
      createReadConfig(dev.key, [first, data, second]),
    );
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${second.nodeName} ${second.nodeId}`);
    fireEvent.click(screen.getAllByRole("button", { name: "Use as time" })[0]);
    await waitFor(async () => {
      const config = await retrieveConfig(draft.key);
      expect(config.time).toEqual(toTimeNode(first));
      expect(config.channels).toEqual([data, second]);
    });
    // The old time node takes the place of the node that replaces it.
    fireEvent.click(screen.getByRole("button", { name: "Use as time" }));
    await waitFor(async () => {
      const config = await retrieveConfig(draft.key);
      expect(config.time).toEqual(toTimeNode(second));
      expect(config.channels).toEqual([data, first]);
    });
    fireEvent.click(screen.getByRole("button", { name: "Move to channels" }));
    await waitFor(async () => {
      const config = await retrieveConfig(draft.key);
      expect(config.time).toBeUndefined();
      expect(config.channels).toEqual([data, first, second]);
    });
    expect(await screen.findByText("Driver clock")).toBeTruthy();
  });

  it("should deploy a migrated task whose time node is disabled", async () => {
    const dev = await createOPCServer(client);
    const ts = createReadChannel({ dataType: "timestamp", disabled: true });
    const data = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ts, data]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${data.nodeName} ${data.nodeId}`);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels[0]).toEqual(ts);
    expect(config.channels[1]).toMatchObject({ nodeId: data.nodeId });
    expect(config.channels[1].channel).not.toBe(0);
  });

  it("should swap the stream rate field for an array size field in array mode", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    await renderRead({ client, taskKey: draft.key });
    // The seeded channel appearing means the task row's config has loaded.
    await screen.findByText(`${ch.nodeName} ${ch.nodeId}`);
    await screen.findByText("Stream rate");
    expect(screen.queryByText("Array size")).toBeNull();

    fireEvent.click(screen.getByText("Array"));
    await screen.findByText("Array size");
    expect(screen.queryByText("Stream rate")).toBeNull();

    fireEvent.click(screen.getByText("Scalar"));
    await screen.findByText("Stream rate");
    expect(screen.queryByText("Array size")).toBeNull();
  });

  it("should fit the stream rate to a low sample rate in scalar mode", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, {
      ...createReadConfig(dev.key, [ch]),
      sampleRate: 2,
      streamRate: 25,
      sampling: { type: "array", size: 1 },
    });
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText("Array size");

    fireEvent.click(screen.getByText("Scalar"));
    await waitFor(async () =>
      expect(await retrieveConfig(draft.key)).toMatchObject({
        sampleRate: 2,
        streamRate: 2,
        sampling: { type: "unary" },
      }),
    );
  });

  it("should save NaN fill when its switch is turned on", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${ch.nodeName} ${ch.nodeId}`);
    const toggle = getLabeledInput("NaN fill");
    expect(toggle.checked).toBe(false);
    fireEvent.click(toggle);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: OPCUA.Task.READ_SCHEMAS,
      });
      expect(saved.config.nanFillEnabled).toBe(true);
    });
  });

  it("should export the channel list to a CSV named after the task", async () => {
    const downloads = captureBrowserDownloads();
    const dev = await createOPCServer(client);
    const pump = createReadChannel({ name: "pump, inlet" });
    const speed = createReadChannel({ field: "Speed", disabled: true });
    const draft = await createDraft(client, createReadConfig(dev.key, [pump, speed]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${speed.nodeName} ${speed.nodeId}`);
    fireEvent.click(screen.getByRole("button", { name: "Export channels to CSV" }));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${draft.name}_channels.csv`);
    expect(new TextDecoder().decode(await downloads.blobs[0].arrayBuffer())).toBe(
      [
        "name,node_name,node_id,field,data_type,enabled,time",
        `"pump, inlet",${pump.nodeName},${pump.nodeId},,float32,true,false`,
        `,${speed.nodeName},${speed.nodeId},Speed,float32,false,false`,
        "",
      ].join("\n"),
    );
  });

  it("should take the time node from the index column of a CSV from 0.62", async () => {
    const dev = await createOPCServer(client);
    const held = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [held]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${held.nodeName} ${held.nodeId}`);
    const motor = uniqueName("motor").replace(/_/g, "");
    const nodeId = `ns=1;s=${motor}`;
    await importCSV([
      "name,node_id,field,data_type,enabled,index",
      `,${held.nodeId},,float32,true,false`,
      `motor_time,${nodeId},,timestamp,true,true`,
      `,${nodeId},Speed,float64,false,false`,
    ]);
    await waitFor(async () =>
      expect(await retrieveConfig(draft.key)).toEqual(
        expect.objectContaining({
          time: { nodeId, nodeName: motor, field: "" },
          channels: [
            held,
            {
              key: OPCUA.Device.nodeIdentity({ nodeId, field: "Speed" }),
              nodeName: `${motor}.Speed`,
              nodeId,
              field: "Speed",
              channel: 0,
              disabled: true,
              dataType: "float64",
              name: "",
            },
          ],
        }),
      ),
    );
    expect(await screen.findByText(motor)).toBeTruthy();
  });

  it("should round trip a CSV of a node that is both the time and a channel", async () => {
    const downloads = captureBrowserDownloads();
    const dev = await createOPCServer(client);
    const clock = createReadChannel({ dataType: "timestamp" });
    const source = await createDraft(client, {
      ...createReadConfig(dev.key, [clock]),
      time: toTimeNode(clock),
    });
    const exported = await renderRead({ client, taskKey: source.key });
    await screen.findAllByText(new RegExp(clock.nodeName));
    fireEvent.click(screen.getByRole("button", { name: "Export channels to CSV" }));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    const rows = new TextDecoder()
      .decode(await downloads.blobs[0].arrayBuffer())
      .split("\n");
    expect(rows).toEqual([
      "name,node_name,node_id,field,data_type,enabled,time",
      `,${clock.nodeName},${clock.nodeId},,timestamp,true,true`,
      `,${clock.nodeName},${clock.nodeId},,timestamp,true,false`,
      "",
    ]);
    exported.unmount();
    const target = await createDraft(client, createReadConfig(dev.key, []));
    await renderRead({ client, taskKey: target.key });
    await importCSV(rows);
    await waitFor(async () => {
      const config = await retrieveConfig(target.key);
      expect(config.time).toEqual(toTimeNode(clock));
      expect(config.channels).toEqual([clock]);
    });
  });

  it("should add the variables under a dropped folder, named from their path", async () => {
    const folder = createFolder();
    const held = createReadChannel({ name: "engine.speed" });
    const { scan, draft, statuses, device } = await renderWithNode(folder, [held]);
    const pressure = `${folder.nodeId}.Tank.Pressure`;
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: {
        channels: [
          {
            nodeId: held.nodeId,
            name: held.nodeName,
            nodeClass: "Variable",
            dataType: "float32",
            isArray: false,
            field: "",
            path: [held.nodeName],
          },
          {
            nodeId: pressure,
            name: "Pressure",
            nodeClass: "Variable",
            dataType: "float64",
            isArray: false,
            field: "",
            path: ["Tank", "Pressure"],
          },
        ],
        truncated: false,
        skipped: [],
      },
    });
    await dragNode(folder.name, held);
    const { args } = await search.answered;
    expect(args).toEqual({ device: device.key, nodeId: folder.nodeId });
    await screen.findByText(`Add 1 variable from ${folder.name}?`);
    expect(statuses).toContainEqual(
      expect.objectContaining({
        variant: "success",
        name: folder.name,
        message: "Found 1 new variable",
      }),
    );
    expect(statuses).not.toContainEqual(
      expect.objectContaining({ variant: "loading", name: folder.name }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(async () =>
      expect(await retrieveChannels(draft.key)).toEqual([
        held,
        {
          key: pressure,
          nodeName: `${folder.name}_Tank_Pressure`,
          nodeId: pressure,
          field: "",
          channel: 0,
          disabled: false,
          dataType: "float64",
          name: "engine.",
        },
      ]),
    );
  });

  it("should mark only a variable that a deploy makes a channel for as new", async () => {
    const { device } = await createScannedDevice(client);
    const [on, off] = [createReadChannel(), createReadChannel({ disabled: true })];
    const draft = await createDraft(client, createReadConfig(device.key, [on, off]));
    await renderRead({ client, taskKey: draft.key });
    const markOf = async ({ nodeName }: OPCUA.Task.ReadChannel) => {
      const [name] = await screen.findAllByText(nodeName);
      const row = name.closest<HTMLElement>('[role="option"]');
      assertDefined(row);
      return within(row).queryByRole("img", { name: "New channel" });
    };
    expect(await markOf(on)).not.toBeNull();
    expect(await markOf(off)).toBeNull();
  });

  it("should number the new channels of folder variables that share a name", async () => {
    const folder = createFolder();
    const held = createReadChannel({ nodeName: `${folder.name}_Tank_Pressure` });
    const { scan, draft } = await renderWithNode(folder, [held]);
    const variable = (path: string[]) => ({
      nodeId: `${folder.nodeId}.${path.join(".")}`,
      name: path.at(-1),
      nodeClass: "Variable",
      dataType: "float64",
      isArray: false,
      field: "",
      path,
    });
    await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: {
        channels: [variable(["Tank", "Pressure"]), variable(["Tank_Pressure"])],
        truncated: false,
        skipped: [],
      },
    });
    await dragNode(folder.name, held);
    fireEvent.click(await screen.findByRole("button", { name: "Add" }));
    const name = held.nodeName;
    await waitFor(async () =>
      expect((await retrieveChannels(draft.key)).map((ch) => ch.nodeName)).toEqual([
        name,
        name,
        name,
      ]),
    );
    for (const planned of [name, `${name}_2`, `${name}_3`])
      expect(await screen.findAllByText(planned)).not.toHaveLength(0);
  });

  it("should browse the server of a device the task moves to", async () => {
    const first = await createScannedDevice(client);
    const second = await createScannedDevice(client);
    const firstNode = createFolder();
    const secondNode = createFolder();
    const draft = await createDraft(client, createReadConfig(first.device.key, []));
    const firstRoot = await answerNextCommand(client, first.scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [firstNode] },
    });
    await renderRead({ client, taskKey: draft.key });
    await firstRoot.answered;
    await screen.findByText(firstNode.name);
    const secondRoot = await answerNextCommand(client, second.scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [secondNode] },
    });
    fireEvent.click(await findDialogTriggerByText(first.device.name));
    await pickOption(second.device.name, "Search OPC UA servers...");
    await secondRoot.answered;
    await screen.findByText(secondNode.name);
    expect(screen.queryByText(firstNode.name)).toBeNull();
  });

  it("should add nothing when the task moves to another server during a search", async () => {
    const first = await createScannedDevice(client);
    const second = await createScannedDevice(client);
    const folder = createFolder();
    const held = createReadChannel();
    const draft = await createDraft(client, createReadConfig(first.device.key, [held]));
    const root = await answerNextCommand(client, first.scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [folder] },
    });
    const statuses: Status.NotificationSpec[] = [];
    await renderRead({
      client,
      taskKey: draft.key,
      onStatuses: (next) => statuses.splice(0, statuses.length, ...next),
    });
    await root.answered;
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    let search: task.Command;
    try {
      await dragNode(folder.name, held);
      search = await awaitCommand(
        streamer,
        first.scan.key,
        OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      );
    } finally {
      streamer.close();
    }
    const secondRoot = await answerNextCommand(client, second.scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [] },
    });
    fireEvent.click(await findDialogTriggerByText(first.device.name));
    await pickOption(second.device.name, "Search OPC UA servers...");
    await secondRoot.answered;
    await answerCommand(client, first.scan, search, {
      data: {
        channels: [
          {
            nodeId: `${folder.nodeId}.Pressure`,
            name: "Pressure",
            nodeClass: "Variable",
            dataType: "float64",
            isArray: false,
            field: "",
            path: ["Pressure"],
          },
        ],
        truncated: false,
        skipped: [],
      },
    });
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "warning",
          name: folder.name,
          message: "Added no variables",
          description: "The task moved to another server during the search.",
        }),
      ),
    );
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(await retrieveChannels(draft.key)).toEqual([held]);
  });

  it("should warn and add nothing when a dropped folder holds no variables", async () => {
    const folder = createFolder();
    const held = createReadChannel();
    const { scan, draft, statuses } = await renderWithNode(folder, [held]);
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: { channels: [], truncated: false, skipped: [] },
    });
    await dragNode(folder.name, held);
    await search.answered;
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "warning",
          name: folder.name,
          message: "Found no new variables",
          description: "No variables are under the folder.",
        }),
      ),
    );
    expect(await retrieveChannels(draft.key)).toEqual([held]);
  });

  it("should say the search stopped early when the reply is truncated", async () => {
    const folder = createFolder();
    const held = createReadChannel();
    const { scan } = await renderWithNode(folder, [held]);
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: {
        channels: [{ ...createVariableNode("float64"), path: ["Pressure"] }],
        truncated: true,
        skipped: [],
      },
    });
    await dragNode(folder.name, held);
    await search.answered;
    await screen.findByText(`Add 1 variable from ${folder.name}?`);
    expect(
      screen.getByText(
        "The search stopped at a limit before it found every variable. Drag folders further down to add the rest.",
      ),
    ).toBeTruthy();
  });

  it("should say why variables are missing from some objects", async () => {
    const folder = createFolder();
    const held = createReadChannel();
    const { scan } = await renderWithNode(folder, [held]);
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: {
        channels: [{ ...createVariableNode("float64"), path: ["Pressure"] }],
        truncated: false,
        skipped: ["ns=1;s=A: Access denied", "ns=1;s=B: Access denied"],
      },
    });
    await dragNode(folder.name, held);
    await search.answered;
    await screen.findByText(`Add 1 variable from ${folder.name}?`);
    expect(
      screen.getByText(
        "Some variables are missing from 2 objects. First reason: ns=1;s=A: Access denied.",
      ),
    ).toBeTruthy();
  });

  it("should replace the search status with the failure when the search fails", async () => {
    const folder = createFolder();
    const held = createReadChannel();
    const { scan, draft, statuses } = await renderWithNode(folder, [held]);
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      variant: "error",
      message: "Failed to browse",
    });
    await dragNode(folder.name, held);
    await search.answered;
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: folder.name,
          message: "Failed to search for variables",
        }),
      ),
    );
    expect(statuses).not.toContainEqual(
      expect.objectContaining({ variant: "loading", name: folder.name }),
    );
    expect(await retrieveChannels(draft.key)).toEqual([held]);
  });

  it("should take no node from the browser of another server", async () => {
    const [node, other] = [
      createVariableNode("float64"),
      createVariableNode("float64"),
    ];
    const scanned = [
      await createScannedDevice(client),
      await createScannedDevice(client),
    ];
    const roots = [
      await answerNextCommand(client, scanned[0].scan, {
        type: OPCUA.Device.BROWSE_COMMAND_TYPE,
        data: { channels: [node] },
      }),
      await answerNextCommand(client, scanned[1].scan, {
        type: OPCUA.Device.BROWSE_COMMAND_TYPE,
        data: { channels: [other] },
      }),
    ];
    const held = createReadChannel();
    const draft = await createDraft(
      client,
      createReadConfig(scanned[0].device.key, [held]),
    );
    const Read = OPCUA.Task.FORMS[OPCUA.Task.READ_TYPE];
    const ReadBesideOther = (props: Task.FormTabProps) =>
      createElement(
        Fragment,
        null,
        createElement(Read, props),
        createElement(ServerBrowser, { server: scanned[1].device.key }),
      );
    await renderTaskFormTab(ReadBesideOther, { client, taskKey: draft.key });
    await awaitEditableForm();
    await Promise.all(roots.map(async ({ answered }) => await answered));
    await dragNode(other.name, held);
    await dragNode(node.name, held);
    await waitFor(async () =>
      expect((await retrieveChannels(draft.key)).map(({ nodeId }) => nodeId)).toEqual([
        held.nodeId,
        node.nodeId,
      ]),
    );
  });

  it("should add a node dragged from the details", async () => {
    const node = createVariableNode("float64");
    const held = createReadChannel();
    const { scan, draft } = await renderWithNode(node, [held]);
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { node, nodeClass: "Variable", browseName: node.name, readable: true },
    });
    fireEvent.click(await screen.findByText(node.name));
    await read.answered;
    // The title can be dragged once the details land. It repeats the name below the
    // tree.
    await screen.findByText(node.nodeId);
    fireEvent.dragStart(screen.getAllByText(node.name)[1], {
      dataTransfer: new DataTransfer(),
    });
    fireEvent.drop(screen.getByText(`${held.nodeName} ${held.nodeId}`), {
      dataTransfer: new DataTransfer(),
    });
    await waitFor(async () =>
      expect(
        (await retrieveChannels(draft.key)).map(({ nodeId, dataType }) => ({
          nodeId,
          dataType,
        })),
      ).toEqual([
        { nodeId: held.nodeId, dataType: held.dataType },
        { nodeId: node.nodeId, dataType: "float64" },
      ]),
    );
  });

  it("should highlight the channel list while a node drags over it", async () => {
    const node = createVariableNode("float64");
    const { scan } = await renderWithNode(node, [createReadChannel()]);
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { node, nodeClass: "Variable", browseName: node.name, readable: true },
    });
    fireEvent.click(await screen.findByText(node.name));
    await read.answered;
    await screen.findByText(node.nodeId);
    const list = document.querySelector(".console-channel-list");
    if (list == null) throw new Error("channel list not rendered");
    expect(dropHighlight(list)).toBe("none");
    fireEvent.dragStart(screen.getAllByText(node.name)[1], {
      dataTransfer: new DataTransfer(),
    });
    await waitFor(() => expect(dropHighlight(list)).toBe("light"));
    fireEvent.dragEnter(list);
    await waitFor(() => expect(dropHighlight(list)).toBe("strong"));
  });

  it("should report an imported CSV row without a node ID and add nothing", async () => {
    const statuses: Status.NotificationSpec[] = [];
    const dev = await createOPCServer(client);
    const held = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [held]));
    await renderRead({
      client,
      taskKey: draft.key,
      onStatuses: (next) => statuses.splice(0, statuses.length, ...next),
    });
    await screen.findByText(`${held.nodeName} ${held.nodeId}`);
    await importCSV(["name,node_id", `pump,ns=1;s=${uniqueName("pump")}`, "tank,"]);
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to import channels",
          description: "Row 3 has no node_id.",
        }),
      ),
    );
    expect(await retrieveChannels(draft.key)).toEqual([held]);
  });
});

describe("Read malformed node IDs", () => {
  it("should import a node ID whose namespace URI holds a bare percent", async () => {
    const dev = await createOPCServer(client);
    const held = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [held]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(`${held.nodeName} ${held.nodeId}`);
    const nodeId = "nsu=urn:100%;s=Level";
    await importCSV(["name,node_id", `,${nodeId}`]);
    await screen.findByText(`Level ${nodeId}`);
    expect(screen.getByText(`${held.nodeName} ${held.nodeId}`)).toBeTruthy();
  });
});

describe("Read structure members", () => {
  it("should add each dropped member of a node once, in the same folder", async () => {
    const { scan, device } = await createScannedDevice(client);
    const held = createReadChannel({ name: "engine.speed" });
    const draft = await createDraft(client, createReadConfig(device.key, [held]));
    const motor = createVariableNode();
    const root = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [motor] },
    });
    await renderRead({ client, taskKey: draft.key });
    await root.answered;
    const members = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: {
        channels: [
          createMember(motor, "Speed", "float64"),
          createMember(motor, "Torque", "float32"),
        ],
      },
    });
    fireEvent.click(await screen.findByText(motor.name));
    await members.answered;
    await dragNode(`${motor.name}.Speed`, held);
    await dragNode(`${motor.name}.Torque`, held);
    await dragNode(`${motor.name}.Speed`, held);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: OPCUA.Task.READ_SCHEMAS,
      });
      expect(
        config.channels.map(({ nodeId, field, name }) => ({ nodeId, field, name })),
      ).toEqual([
        { nodeId: held.nodeId, field: "", name: "engine.speed" },
        { nodeId: motor.nodeId, field: "Speed", name: "engine." },
        { nodeId: motor.nodeId, field: "Torque", name: "engine." },
      ]);
    });
  });
});
