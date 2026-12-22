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
  framer,
  opcua,
  panel,
  project,
  rack,
  status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { deep, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { OPCUA } from "@/feature/opcua";
import {
  createMember,
  createOPCServer,
  createScannedDevice,
  createVariableNode,
  dragNode,
} from "@/feature/opcua/testutil";
import {
  answerCommand,
  answerNextCommand,
  awaitCommand,
  awaitEditableForm,
  awaitTare,
  clickFailedDeploy,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  reportTaskStopped,
  START_FAILURE,
} from "@/platform/task/testutil";
import {
  captureBrowserDownloads,
  fakePickedFile,
  findDialogTriggerByText,
  findIconButton,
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
) => await client.tasks.create({ ...ZERO_DRAFT, config }, OPCUA.Task.READ_SCHEMAS);

const retrieveConfig = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: OPCUA.Task.READ_SCHEMAS })).config;

const retrieveChannels = async (key: string) => (await retrieveConfig(key)).channels;

// The name of the index that a deploy of a draft creates for the server.
const createIndexName = (server: string): string =>
  `${channel.escapeInvalidName(server)}_time_for_${channel.escapeInvalidName(ZERO_DRAFT.name)}`;

const retrieveCreatedIndex = async (server: string) =>
  await client.channels.retrieve({ name: [createIndexName(server)] });

// The reads that the server binds, the unresolved ones included.
const retrieveReads = async (server: string) =>
  (await OPCUA.Device.retrieveTarget(client, server)).bindings.reads;

// A user who can deploy a read task and create channels, and retrieve only the
// channels at keys.
const createDeployer = async (keys: channel.Key[]) => {
  const command = await client.channels.retrieve(task.COMMAND_CHANNEL_NAME);
  const restricted = await createTestClientWithPolicy(client, [
    {
      name: "opcua deploy",
      objects: [
        task.TYPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
        opcua.server.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
        project.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve", "create", "update"],
    },
    {
      name: "opcua task command",
      objects: [framer.TYPE_RESOURCE_ID, channel.resourceID(command.key)],
      actions: ["retrieve", "create", "update"],
    },
    {
      name: "opcua new channels",
      objects: [channel.TYPE_RESOURCE_ID],
      actions: ["create"],
    },
    ...(keys.length === 0
      ? []
      : [
          {
            name: "opcua own channels",
            objects: keys.map((key) => channel.resourceID(key)),
            actions: ["retrieve" as const],
          },
        ]),
  ]);
  onTestFinished(async () => await restricted.close());
  return restricted;
};

// The channels that client.channels.create made since spy began.
const createdChannels = async (spy: {
  mock: { results: { value: unknown }[] };
}): Promise<channel.Channel[]> =>
  (
    await Promise.all(
      spy.mock.results.map(
        ({ value }) => value as Promise<channel.Channel | channel.Channel[]>,
      ),
    )
  ).flat();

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
    const draft = await client.tasks.create({
      ...ZERO_DRAFT,
      config: OPCUA.Task.READ_SCHEMAS.config.parse({}),
    });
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

  it("should create channels under an index named for the server and task", async () => {
    const dev = await createOPCServer(client);
    const chA = createReadChannel();
    const chB = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [chA, chB]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(chA.nodeName));
    await screen.findByText(new RegExp(chB.nodeName));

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

    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const [index] = await retrieveCreatedIndex(dev.name);
    expect(index.isIndex).toBe(true);

    for (const ch of config.channels) {
      const created = await client.channels.retrieve(ch.channel);
      expect(created.index).toBe(index.key);
      expect(created.dataType.toString()).toBe("float32");
    }
    expect(
      OPCUA.Device.readChannel(bindings, { nodeId: chA.nodeId, field: "", channel: 0 }),
    ).toBe(config.channels[0].channel);
    expect(
      OPCUA.Device.readChannel(bindings, { nodeId: chB.nodeId, field: "", channel: 0 }),
    ).toBe(config.channels[1].channel);
  });

  it("should map structure field channels by node and field on deploy", async () => {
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
    await screen.findByText(new RegExp(y.nodeName));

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
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    expect(config.channels.every(({ channel }) => channel !== 0)).toBe(true);
    expect(bindings.reads).toHaveLength(2);
    config.channels.forEach(({ field, channel }) =>
      expect(OPCUA.Device.readChannel(bindings, { nodeId, field, channel: 0 })).toBe(
        channel,
      ),
    );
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
    await screen.findByText(new RegExp(x.nodeName));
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

  it("should not give a new task the index of another task on the same server", async () => {
    const dev = await createOPCServer(client);
    const deployNew = async (ch: OPCUA.Task.ReadChannel) => {
      const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
      const view = await renderRead({ client, taskKey: draft.key });
      await screen.findByText(new RegExp(ch.nodeName));
      const deployed = await deployAndAwaitTask(
        client,
        view.container,
        draft.key,
        OPCUA.Task.READ_SCHEMAS,
      );
      await reportTaskStopped(client, deployed.payload);
      view.unmount();
      return await client.channels.retrieve(deployed.config.channels[0].channel);
    };
    const first = await deployNew(createReadChannel());
    const second = await deployNew(createReadChannel());
    expect(second.index).not.toBe(first.index);
  });

  it("should deploy when the server binds a node to a channel the caller cannot retrieve", async () => {
    const dev = await createOPCServer(client);
    const index = await client.channels.create({
      name: uniqueName("opcua_time"),
      dataType: "timestamp",
      isIndex: true,
    });
    const [held, hidden] = await client.channels.create([
      { name: uniqueName("held"), dataType: "float32", index: index.key },
      { name: uniqueName("hidden"), dataType: "float32", index: index.key },
    ]);
    const ch = createReadChannel({ channel: held.key });
    const other = createReadChannel();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const bound = deep.copy(bindings);
    OPCUA.Device.bindRead(bound, ch, held.key);
    OPCUA.Device.bindRead(bound, other, hidden.key);
    await OPCUA.Device.writeBindings(client, dev.key, bindings, bound);
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const restricted = await createDeployer([held.key, index.key]);
    const { container } = await renderRead({ client: restricted, taskKey: draft.key });
    await screen.findAllByText(held.name);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(held.key);
    expect(await retrieveReads(dev.key)).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ node: other.nodeId, channel: hidden.key }),
      ]),
    );
  });

  it("should refuse at the node when the server binds it to a channel the caller cannot retrieve", async () => {
    const dev = await createOPCServer(client);
    const index = await client.channels.create({
      name: uniqueName("opcua_time"),
      dataType: "timestamp",
      isIndex: true,
    });
    const hidden = await client.channels.create({
      name: uniqueName("hidden"),
      dataType: "float32",
      index: index.key,
    });
    const ch = createReadChannel();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const bound = deep.copy(bindings);
    OPCUA.Device.bindRead(bound, ch, hidden.key);
    await OPCUA.Device.writeBindings(client, dev.key, bindings, bound);
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const restricted = await createDeployer([]);
    const create = vi.spyOn(restricted.channels, "create");
    const { container } = await renderRead({ client: restricted, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    await clickFailedDeploy(container);
    expect(await retrieveReads(dev.key)).toEqual([
      expect.objectContaining({ node: ch.nodeId, channel: hidden.key }),
    ]);
    expect(create).not.toHaveBeenCalled();
    const refusal =
      `A channel that you cannot see reads ${ch.nodeName} (${ch.nodeId}). A user ` +
      "who can see that channel must unbind it from the node or deploy this task.";
    const footer = (await screen.findAllByText(refusal)).length;
    const [item] = screen.getAllByRole("option");
    fireEvent.pointerOver(within(item).getByText(new RegExp(ch.nodeName)), {
      pointerType: "mouse",
    });
    await waitFor(() =>
      expect(screen.getAllByText(refusal).length).toBeGreaterThan(footer),
    );
    expect(document.body.textContent).not.toContain(hidden.name);
    expect((await retrieveConfig(draft.key)).channels[0].channel).toBe(0);
  });

  it("should keep a virtual channel that the server binds to its node", async () => {
    const dev = await createOPCServer(client);
    const virtual = await client.channels.create({
      name: uniqueName("opcua_virtual"),
      dataType: "float32",
      virtual: true,
    });
    const ch = createReadChannel({ channel: virtual.key });
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const bound = deep.copy(bindings);
    OPCUA.Device.bindRead(bound, ch, virtual.key);
    await OPCUA.Device.writeBindings(client, dev.key, bindings, bound);
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findAllByText(virtual.name);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(virtual.key);
    expect(await retrieveReads(dev.key)).toEqual([
      expect.objectContaining({ node: ch.nodeId, channel: virtual.key }),
    ]);
    expect(await retrieveCreatedIndex(dev.name)).toEqual([]);
  });

  it("should deploy after a failed deploy that created the index", async () => {
    const dev = await createOPCServer(client);
    const taken = await client.channels.create({
      name: uniqueName("taken"),
      dataType: "float32",
      virtual: true,
    });
    const ch = createReadChannel({ name: taken.name });
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(taken.name);
    await clickFailedDeploy(container);
    expect(await retrieveCreatedIndex(dev.name)).toEqual([]);
    await client.channels.delete(taken.key);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    const [index] = await retrieveCreatedIndex(dev.name);
    const created = await client.channels.retrieve(config.channels[0].channel);
    expect(created.index).toBe(index.key);
  });

  it("should deploy after a failed bindings write", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    vi.spyOn(client.opcua.servers, "dispatch").mockRejectedValueOnce(
      new Error("dispatch failed"),
    );
    await clickFailedDeploy(container);
    expect(await retrieveCreatedIndex(dev.name)).toEqual([]);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    const [index] = await retrieveCreatedIndex(dev.name);
    const created = await client.channels.retrieve(config.channels[0].channel);
    expect(created.index).toBe(index.key);
  });

  it.each([
    ["a custom name", () => uniqueName("opcua_read")],
    ["the default name", () => ""],
  ])(
    "should deploy after a lost connection left a new channel with %s",
    async (_, createName) => {
      const dev = await createOPCServer(client);
      const ch = createReadChannel({ name: createName() });
      const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
      const { container } = await renderRead({ client, taskKey: draft.key });
      await screen.findByText(new RegExp(ch.name === "" ? ch.nodeName : ch.name));
      const error = new Error("the connection is lost");
      vi.spyOn(client.opcua.servers, "dispatch").mockRejectedValueOnce(error);
      vi.spyOn(client.channels, "delete").mockRejectedValueOnce(error);
      // The failed cleanup logs its error.
      vi.spyOn(console, "error").mockImplementation(() => {});
      await clickFailedDeploy(container);
      const left = await client.channels.retrieve(
        ch.name === "" ? ch.nodeName : ch.name,
      );
      const { config } = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        OPCUA.Task.READ_SCHEMAS,
      );
      expect(config.channels[0].channel).toBe(left.key);
    },
  );

  it("should number the index and leave alone the channel that holds its name", async () => {
    const dev = await createOPCServer(client);
    const name = createIndexName(dev.name);
    const taken = await client.channels.create({
      name,
      dataType: "timestamp",
      isIndex: true,
    });
    await client.write(TimeStamp.now(), { [taken.key]: [TimeStamp.now()] });
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    const [index] = await client.channels.retrieve({ name: [`${name}_2`] });
    expect(index.isIndex).toBe(true);
    const created = await client.channels.retrieve(config.channels[0].channel);
    expect(created.index).toBe(index.key);
    expect(await client.channels.retrieve({ name: [name] })).toEqual([
      expect.objectContaining({ key: taken.key }),
    ]);
  });

  it("should delete the channels it created and keep those it found when the bindings write fails", async () => {
    const dev = await createOPCServer(client);
    const index = await client.channels.create({
      name: uniqueName("opcua_time"),
      dataType: "timestamp",
      isIndex: true,
    });
    const found = await client.channels.create({
      name: uniqueName("found"),
      dataType: "float32",
      index: index.key,
    });
    const mapped = createReadChannel();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const bound = deep.copy(bindings);
    OPCUA.Device.bindRead(bound, mapped, found.key);
    await OPCUA.Device.writeBindings(client, dev.key, bindings, bound);
    const ch = createReadChannel();
    const draft = await createDraft(
      client,
      createReadConfig(dev.key, [{ ...mapped, channel: found.key }, ch]),
    );
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    const create = vi.spyOn(client.channels, "create");
    vi.spyOn(client.opcua.servers, "dispatch").mockRejectedValueOnce(
      new Error("dispatch failed"),
    );
    await clickFailedDeploy(container);
    const created = await createdChannels(create);
    expect(created.map(({ index }) => index)).toEqual([index.key]);
    expect(
      await client.channels.retrieve({
        where: { key: { in: created.map((c) => c.key) } },
      }),
    ).toEqual([]);
    expect(await client.channels.retrieve([index.key, found.key])).toHaveLength(2);
    expect(await retrieveReads(dev.key)).toEqual([
      expect.objectContaining({ node: mapped.nodeId, channel: found.key }),
    ]);
  });

  it("should delete the data channels before the index it created", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    const create = vi.spyOn(client.channels, "create");
    const del = vi.spyOn(client.channels, "delete");
    vi.spyOn(client.opcua.servers, "dispatch").mockRejectedValueOnce(
      new Error("dispatch failed"),
    );
    await clickFailedDeploy(container);
    const [index, data] = await createdChannels(create);
    expect(index.isIndex).toBe(true);
    expect(data.index).toBe(index.key);
    expect(del.mock.calls).toEqual([[[data.key, index.key]]]);
    expect(await retrieveCreatedIndex(dev.name)).toEqual([]);
  });

  it("should show the deploy error when the cleanup fails", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
    vi.spyOn(client.opcua.servers, "dispatch").mockRejectedValueOnce(
      new Error("dispatch failed"),
    );
    vi.spyOn(client.channels, "delete").mockRejectedValueOnce(
      new Error("delete failed"),
    );
    const logged = vi.spyOn(console, "error").mockImplementation(() => {});
    await clickFailedDeploy(container);
    expect(await screen.findByText(/dispatch failed/)).toBeTruthy();
    expect(screen.queryByText(/delete failed/)).toBeNull();
    expect(logged).toHaveBeenCalledWith(
      expect.objectContaining({ message: "delete failed" }),
    );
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
    fireEvent.pointerOver(within(row).getByText(new RegExp(ch.nodeName)), {
      pointerType: "mouse",
    });
    expect(
      await screen.findByText("Array sampling cannot read structure fields"),
    ).toBeTruthy();
    expect(onStatuses.mock.calls.flat(2)).not.toContainEqual(START_FAILURE);
  });

  it("should bind a new entry to the channel the device already maps", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const firstDraft = await createDraft(client, createReadConfig(dev.key, [ch]));
    const first = await renderRead({ client, taskKey: firstDraft.key });
    const firstTask = await deployAndAwaitTask(
      client,
      first.container,
      firstDraft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    first.unmount();
    const existing = await client.channels.retrieve(
      firstTask.config.channels[0].channel,
    );
    const secondDraft = await createDraft(client, createReadConfig(dev.key, [ch]));
    await renderRead({ client, taskKey: secondDraft.key });
    await screen.findByText(existing.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: secondDraft.key,
        schemas: OPCUA.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0].channel).toBe(existing.key);
    });
  });

  it("should time the task by the node used as time and keep its index on redeploy", async () => {
    const dev = await createOPCServer(client);
    const ts = createReadChannel({ dataType: "timestamp" });
    const data = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ts, data]));
    const first = await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ts.nodeName));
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
    const [index] = await retrieveCreatedIndex(dev.name);
    const created = await client.channels.retrieve(deployed.config.channels[0].channel);
    expect(created.index).toBe(index.key);
    const afterFirst = await retrieveReads(dev.key);
    expect(afterFirst).toEqual([
      expect.objectContaining({ node: data.nodeId, channel: created.key }),
    ]);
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
    const afterSecond = await retrieveReads(dev.key);
    expect(afterSecond).toEqual(afterFirst);
    expect(await retrieveCreatedIndex(dev.name)).toHaveLength(1);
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
    await screen.findByText(new RegExp(second.nodeName));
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
    await screen.findByText(new RegExp(data.nodeName));
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      OPCUA.Task.READ_SCHEMAS,
    );
    expect(config.channels[0]).toEqual(ts);
    expect(await retrieveReads(dev.key)).toEqual([
      expect.objectContaining({
        node: data.nodeId,
        channel: config.channels[1].channel,
      }),
    ]);
  });

  describe("a migrated task that keeps an index channel", () => {
    const createMigrated = async () => {
      const dev = await createOPCServer(client);
      const index = await client.channels.create({
        name: uniqueName("opcua_time"),
        dataType: "timestamp",
        isIndex: true,
      });
      const ts = createReadChannel({ dataType: "timestamp", channel: index.key });
      return { dev, index, ts };
    };

    it("should deploy and keep the index channel with no binding", async () => {
      const { dev, index, ts } = await createMigrated();
      const draft = await createDraft(client, createReadConfig(dev.key, [ts]));
      const { container } = await renderRead({ client, taskKey: draft.key });
      await screen.findAllByText(index.name);
      const { config } = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        OPCUA.Task.READ_SCHEMAS,
      );
      expect(config.channels).toEqual([ts]);
      expect(await retrieveReads(dev.key)).toEqual([]);
      expect(await retrieveCreatedIndex(dev.name)).toEqual([]);
    });

    it("should give a data channel added to the task a new index", async () => {
      const { dev, index, ts } = await createMigrated();
      const data = createReadChannel();
      const draft = await createDraft(client, createReadConfig(dev.key, [ts, data]));
      const { container } = await renderRead({ client, taskKey: draft.key });
      await screen.findByText(new RegExp(data.nodeName));
      const { config } = await deployAndAwaitTask(
        client,
        container,
        draft.key,
        OPCUA.Task.READ_SCHEMAS,
      );
      expect(config.channels[0].channel).toBe(index.key);
      const created = await client.channels.retrieve(config.channels[1].channel);
      const [newIndex] = await retrieveCreatedIndex(dev.name);
      expect(created.index).toBe(newIndex.key);
      expect(await retrieveReads(dev.key)).toEqual([
        expect.objectContaining({ node: data.nodeId, channel: created.key }),
      ]);
    });
  });

  it("should swap the stream rate field for an array size field in array mode", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    await renderRead({ client, taskKey: draft.key });
    // The seeded channel appearing means the task row's config has loaded.
    await screen.findByText(new RegExp(ch.nodeName));
    await screen.findByText("Stream rate");
    expect(screen.queryByText("Array size")).toBeNull();

    fireEvent.click(screen.getByText("Array"));
    await screen.findByText("Array size");
    expect(screen.queryByText("Stream rate")).toBeNull();

    fireEvent.click(screen.getByText("Scalar"));
    await screen.findByText("Stream rate");
    expect(screen.queryByText("Array size")).toBeNull();
  });

  it("should save NaN fill when its switch is turned on", async () => {
    const dev = await createOPCServer(client);
    const ch = createReadChannel();
    const draft = await createDraft(client, createReadConfig(dev.key, [ch]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(ch.nodeName));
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
    await screen.findByText(new RegExp(speed.nodeName));
    fireEvent.click(screen.getByRole("button", { name: "Export channels to CSV" }));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe("OPC UA read task_channels.csv");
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
    await screen.findByText(new RegExp(held.nodeName));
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
    const held = createReadChannel();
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
          name: "",
        },
      ]),
    );
  });

  it("should number a folder variable whose name the task already has", async () => {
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
    await waitFor(async () =>
      expect((await retrieveChannels(draft.key)).map((ch) => ch.nodeName)).toEqual([
        held.nodeName,
        `${folder.name}_Tank_Pressure_2`,
        `${folder.name}_Tank_Pressure_3`,
      ]),
    );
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

  it("should say why the server did not browse some objects", async () => {
    const folder = createFolder();
    const held = createReadChannel();
    const { scan } = await renderWithNode(folder, [held]);
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: {
        channels: [{ ...createVariableNode("float64"), path: ["Pressure"] }],
        truncated: false,
        skipped: ["ns=1;s=A: Access denied.", "ns=1;s=B: Access denied."],
      },
    });
    await dragNode(folder.name, held);
    await search.answered;
    await screen.findByText(`Add 1 variable from ${folder.name}?`);
    expect(
      screen.getByText(
        "The server did not browse 2 objects, so their variables are missing. First failure: ns=1;s=A: Access denied.",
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
    fireEvent.drop(screen.getByText(new RegExp(held.nodeName)), {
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
    await screen.findByText(new RegExp(held.nodeName));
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
    const { bindings } = await OPCUA.Device.retrieveTarget(client, dev.key);
    const index = await client.channels.create({
      name: uniqueName("opcua_time"),
      dataType: "timestamp",
      isIndex: true,
    });
    const bound = await client.channels.create({
      name: uniqueName("opcua_ch"),
      dataType: "float32",
      index: index.key,
    });
    const after = deep.copy(bindings);
    after.reads.push({ node: held.nodeId, field: "", channel: bound.key });
    await OPCUA.Device.writeBindings(client, dev.key, bindings, after);
    const draft = await createDraft(client, createReadConfig(dev.key, [held]));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText(new RegExp(held.nodeName));
    const nodeId = "nsu=urn:100%;s=Level";
    await importCSV(["name,node_id", `,${nodeId}`]);
    await screen.findByText(`Level ${nodeId}`);
    expect(screen.getByText(new RegExp(held.nodeName))).toBeTruthy();
  });
});

describe("Read structure members", () => {
  it("should add each dropped member of a node once", async () => {
    const { scan, device } = await createScannedDevice(client);
    const held = createReadChannel();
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
      expect(config.channels.map(({ nodeId, field }) => ({ nodeId, field }))).toEqual([
        { nodeId: held.nodeId, field: "" },
        { nodeId: motor.nodeId, field: "Speed" },
        { nodeId: motor.nodeId, field: "Torque" },
      ]);
    });
  });
});
