// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type opcua, task, TimeSpan } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createScannedDevice } from "@/feature/opcua/testutil";
import { answerNextCommand } from "@/platform/task/testutil";
import { createConsoleWrapper } from "@/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedOPCUAServers: true } };
});

const client = createTestClient();

const TANK: OPCUA.Device.ScannedNode = {
  key: "ns=2;s=TankPressure",
  nodeId: "ns=2;s=TankPressure",
  name: "TankPressure",
  nodeClass: "Variable",
  dataType: "float64",
  isArray: false,
  field: "",
};

const renderBrowser = async (
  connection: opcua.server.New["connection"],
  channels: OPCUA.Device.ScannedNode[] = [],
) => {
  const { scan, device } = await createScannedDevice(client);
  const server = await client.opcua.servers.create({
    rack: device.rack,
    name: uniqueName("opcua_server"),
    connection,
  });
  const root = await answerNextCommand(client, scan, {
    type: OPCUA.Device.BROWSE_COMMAND_TYPE,
    data: { channels },
  });
  const { wrapper } = await createConsoleWrapper({ client });
  const target = await OPCUA.Device.retrieveTarget(client, server.key);
  render(<OPCUA.Device.Browser target={target} />, { wrapper });
  return { target, scan, args: (await root.answered).args };
};

describe("Browser with typed servers", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should browse with the connection of the server in place of a key", async () => {
    const { args } = await renderBrowser({ endpoint: "opc.tcp://plc:4840" });
    expect(args).toMatchObject({
      serverConnection: { endpoint: "opc.tcp://plc:4840" },
      nodeId: "",
    });
    expect(args).not.toHaveProperty("device");
  });

  it("should send a connection with a password through a grant", async () => {
    const password = await client.secrets.create({
      name: uniqueName("opcua_password"),
      source: "stored",
      value: "hunter2",
    });
    const { args } = await renderBrowser({
      endpoint: "opc.tcp://plc:4840",
      auth: { type: "username", username: "op", password: password.key },
    });
    expect(args).toEqual({ grant: expect.any(String) });
  });

  it("should wait the Driver default read node timeout when unset", async () => {
    const { target } = await renderBrowser({ endpoint: "opc.tcp://plc:4840" });
    const clientTimeout = new TimeSpan(target.connection?.clientTimeout ?? 0);
    expect(target.readNodeTimeout).toEqual(
      clientTimeout.mult(2).add(TimeSpan.seconds(22)),
    );
  });

  it("should read a selected node through the connection of the server", async () => {
    const sent = vi.spyOn(task.Task.prototype, "executeCommandSync");
    const { target, scan } = await renderBrowser(
      {
        endpoint: "opc.tcp://plc:4840",
        readNodeTimeout: TimeSpan.seconds(3).nanoseconds,
      },
      [TANK],
    );
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: {
        node: TANK,
        nodeClass: "Variable",
        browseName: TANK.name,
        typeName: "Double",
      },
    });
    fireEvent.click(await screen.findByText(TANK.name));
    const { args } = await read.answered;
    expect(args).toMatchObject({
      serverConnection: { endpoint: "opc.tcp://plc:4840" },
      nodeId: TANK.nodeId,
    });
    expect(args).not.toHaveProperty("device");
    await screen.findByText("Double");
    const clientTimeout = new TimeSpan(target.connection?.clientTimeout ?? 0);
    expect(sent).toHaveBeenCalledWith(
      expect.objectContaining({
        type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
        timeout: clientTimeout.mult(2).add(TimeSpan.seconds(5)),
      }),
    );
  });
});
