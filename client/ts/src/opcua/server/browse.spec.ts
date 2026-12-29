// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { caseconv, DataType, id, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import type { opcua } from "@/opcua";
import { task } from "@/task";
import { createTestClient, type DriverReply } from "@/testutil";

const client = createTestClient();

/**
 * Answers the next command to the scan task as a Driver does. Resolves once it listens,
 * with a promise that resolves with the command after the answer is written.
 */
const answerNextCommand = async (
  scan: task.Task,
  { data, ...reply }: DriverReply,
): Promise<{ answered: Promise<task.Command> }> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const respond = async (): Promise<task.Command> => {
    try {
      for (;;) {
        const frame = await streamer.read();
        for (const sample of frame.get(task.COMMAND_CHANNEL_NAME)) {
          const cmd = task.commandZ.parse(caseconv.snakeToCamel(sample));
          if (cmd.task !== scan.key) continue;
          await client.statuses.set({
            key: id.create(),
            name: "OPC UA Scanner",
            ...reply,
            owner: task.resourceID(scan.key),
            details: { running: false, cmd: cmd.key, rack: scan.rack, data },
          });
          return cmd;
        }
      }
    } finally {
      streamer.close();
    }
  };
  return { answered: respond() };
};

const createScan = async (): Promise<{
  server: opcua.server.Server;
  scan: task.Task;
}> => {
  const rack = await client.racks.create({ name: "opcua-browse-test" });
  const server = await client.opcua.servers.create({
    rack: rack.key,
    name: uniqueName("PLC"),
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });
  const scan = await client.tasks.create({
    name: "OPC UA Scanner",
    rack: rack.key,
    type: "opc_scan",
    config: {},
    internal: true,
  });
  return { server, scan };
};

const TANK = {
  nodeId: "ns=2;s=Tank",
  name: "Tank",
  nodeClass: "Variable",
  dataType: "float32",
  isArray: false,
};

const FOLDER = {
  nodeId: "ns=2;s=Folder",
  name: "Folder",
  nodeClass: "Object",
  dataType: "",
  isArray: false,
  field: "",
};

describe("OPC UA server browse", () => {
  it("should send the browse command and read the reply as typed nodes", async () => {
    const { server, scan } = await createScan();
    const { answered } = await answerNextCommand(scan, {
      variant: "success",
      message: "Browsed nodes",
      data: { channels: [TANK, FOLDER], truncated: true },
    });
    const result = await client.opcua.servers.browse(server, { nodeID: "ns=2;s=L" });
    const cmd = await answered;
    expect(cmd.type).toBe("browse");
    expect(cmd.args).toEqual({ device: server.key, nodeId: "ns=2;s=L", field: "" });
    expect(result.truncated).toBe(true);
    expect(result.warning).toBeUndefined();
    expect(result.nodes.map(({ nodeID }) => nodeID)).toEqual([
      "ns=2;s=Tank",
      "ns=2;s=Folder",
    ]);
    expect(result.nodes[0].dataType).toEqual(DataType.FLOAT32);
    expect(result.nodes[0].field).toBe("");
    expect(result.nodes[1].dataType).toBeUndefined();
  });

  it("should set the warning of a warning reply", async () => {
    const { server, scan } = await createScan();
    const { answered } = await answerNextCommand(scan, {
      variant: "warning",
      message: "Failed to list structure members",
      description: "BadTypeDefinitionInvalid",
      data: { channels: [TANK] },
    });
    const result = await client.opcua.servers.browse(server);
    await answered;
    expect(result.nodes).toHaveLength(1);
    expect(result.warning).toBe("BadTypeDefinitionInvalid");
  });

  it("should throw the status of an error reply", async () => {
    const { server, scan } = await createScan();
    const { answered } = await answerNextCommand(scan, {
      variant: "error",
      message: "Failed to browse nodes",
      description: "BadNodeIdUnknown",
    });
    await expect(client.opcua.servers.browse(server)).rejects.toThrow(
      "Failed to browse nodes",
    );
    await answered;
  });

  it("should send the browse variables command and read the variables with their paths", async () => {
    const { server, scan } = await createScan();
    const { answered } = await answerNextCommand(scan, {
      variant: "success",
      message: "Found variables",
      data: {
        channels: [{ ...TANK, path: ["Line1", "Tank"] }],
        truncated: true,
        skipped: ["BadNodeIdUnknown"],
      },
    });
    const result = await client.opcua.servers.browseVariables(server, {
      nodeID: "ns=2;s=L",
    });
    const cmd = await answered;
    expect(cmd.type).toBe("browse_variables");
    expect(cmd.args).toEqual({ device: server.key, nodeId: "ns=2;s=L" });
    expect(result.variables).toHaveLength(1);
    expect(result.variables[0].nodeID).toBe("ns=2;s=Tank");
    expect(result.variables[0].dataType).toEqual(DataType.FLOAT32);
    expect(result.variables[0].path).toEqual(["Line1", "Tank"]);
    expect(result.truncated).toBe(true);
    expect(result.skipped).toEqual(["BadNodeIdUnknown"]);
  });

  it("should throw the status of an error reply to a variables search", async () => {
    const { server, scan } = await createScan();
    const { answered } = await answerNextCommand(scan, {
      variant: "error",
      message: "Failed to find variables",
      description: "BadNodeIdUnknown",
    });
    await expect(client.opcua.servers.browseVariables(server)).rejects.toThrow(
      "Failed to find variables",
    );
    await answered;
  });

  it("should throw a not found error for a server that does not exist", async () => {
    await expect(client.opcua.servers.browse(uuid.create())).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should throw a not found error when the rack has no scan task", async () => {
    const rack = await client.racks.create({ name: "opcua-browse-test" });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("PLC"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    await expect(client.opcua.servers.browse(server)).rejects.toThrow(NotFoundError);
  });

  it("should throw a not found error when variables are searched for a server that does not exist", async () => {
    await expect(client.opcua.servers.browseVariables(uuid.create())).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should throw a not found error when variables are searched on a rack with no scan task", async () => {
    const rack = await client.racks.create({ name: "opcua-browse-variables-test" });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("PLC"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    await expect(client.opcua.servers.browseVariables(server)).rejects.toThrow(
      NotFoundError,
    );
  });
});
