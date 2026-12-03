// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createOPCDevice, dragNode } from "@/feature/opcua/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import {
  answerNextCommand,
  awaitEditableForm,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
  reportTaskStopped,
} from "@/platform/task/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedOPCUAServers: true } };
});

const client = createTestClient();

preloadForms(OPCUA.Task.FORMS);

const createReadChannel = (): OPCUA.Task.ReadChannel => {
  const nodeName = uniqueName("node").replace(/_/g, "");
  const nodeId = `nsu=urn:bench;s=${nodeName}`;
  return {
    key: nodeId,
    nodeId,
    nodeName,
    channel: 0,
    disabled: false,
    isIndex: false,
    dataType: "float32",
    name: "",
    field: "",
  };
};

// Task configs still reference the generic device table, so the server keeps a legacy
// device under its key, as a migrated server does.
const createServer = async (rack: number, endpoint: string) => {
  const server = await client.opcua.servers.create({
    rack,
    name: uniqueName("opcua_server"),
    connection: { endpoint },
  });
  await createOPCDevice(client, { rack, key: server.key });
  return server;
};

const createDraft = async (device: string, channels: OPCUA.Task.ReadChannel[]) =>
  await client.tasks.create(
    {
      name: "OPC UA read task",
      type: OPCUA.Task.READ_TYPE,
      config: { ...OPCUA.Task.READ_SCHEMAS.config.parse({}), device, channels },
    },
    OPCUA.Task.READ_SCHEMAS,
  );

const deploy = async (
  taskKey: string,
  { nodeName, nodeId }: OPCUA.Task.ReadChannel,
) => {
  const { container, unmount } = await renderTaskFormTab(
    OPCUA.Task.FORMS[OPCUA.Task.READ_TYPE],
    { client, taskKey },
  );
  await awaitEditableForm();
  await screen.findByText(`${nodeName} ${nodeId}`);
  const deployed = await deployAndAwaitTask(
    client,
    container,
    taskKey,
    OPCUA.Task.READ_SCHEMAS,
  );
  await reportTaskStopped(client, deployed.payload);
  unmount();
  return deployed;
};

describe("Read with typed servers", () => {
  it("should bind the channels on the server and keep them on reconfigure", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await createServer(rack.key, "opc.tcp://localhost:4840");
    const channels = [createReadChannel(), createReadChannel()];
    const draft = await createDraft(server.key, channels);
    const first = await deploy(draft.key, channels[0]);
    expect(first.rack).toBe(rack.key);
    const keys = first.config.channels.map(({ channel }) => channel);
    keys.forEach((key) => expect(key).not.toBe(0));
    const { reads } = await client.opcua.servers.retrieve({ key: server.key });
    const { index } = await client.channels.retrieve(keys[0]);
    expect(reads).toEqual(
      expect.arrayContaining(
        channels.map(({ nodeId }, i) => ({
          key: String(keys[i]),
          node: nodeId,
          field: "",
          index,
          channel: keys[i],
        })),
      ),
    );
    expect(reads).toHaveLength(2);

    const second = await deploy(draft.key, channels[0]);
    expect(second.config.channels.map(({ channel }) => channel)).toEqual(keys);
    const after = await client.opcua.servers.retrieve({ key: server.key });
    expect(after.reads).toEqual(reads);
  });

  it("should search a dropped folder through the connection of the server", async () => {
    const rack = await createRunningRack(client, "opc");
    const scan = await rack.createTask({
      name: uniqueName("opcua_scan"),
      type: OPCUA.Device.SCAN_TYPE,
      config: {},
    });
    const server = await createServer(rack.key, "opc.tcp://plc:4840");
    const held = createReadChannel();
    const draft = await createDraft(server.key, [held]);
    const folderName = uniqueName("Line").replace(/_/g, "");
    const folder: OPCUA.Device.ScannedNode = {
      key: `ns=1;s=${folderName}`,
      nodeId: `ns=1;s=${folderName}`,
      name: folderName,
      nodeClass: "Object",
      dataType: "",
      isArray: false,
      field: "",
    };
    const root = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [folder] },
    });
    await renderTaskFormTab(OPCUA.Task.FORMS[OPCUA.Task.READ_TYPE], {
      client,
      taskKey: draft.key,
    });
    await awaitEditableForm();
    await root.answered;
    const search = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_VARIABLES_COMMAND_TYPE,
      data: { channels: [], truncated: false, skipped: [] },
    });
    await dragNode(folder.name, held);
    const { args } = await search.answered;
    expect(args).toMatchObject({
      serverConnection: { endpoint: "opc.tcp://plc:4840" },
      nodeId: folder.nodeId,
    });
    expect(args).not.toHaveProperty("device");
  });
});
