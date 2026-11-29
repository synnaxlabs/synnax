// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSaveTrigger, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand } from "@/platform/task/testutil";

const client = createTestClient();

const TEST_CONNECTION = { type: OPCUA.Device.TEST_CONNECTION_COMMAND_TYPE };

const openOnRunningRack = async () => {
  const rack = await createRunningRack(client, "opc");
  const scan = await rack.createTask({
    name: uniqueName("opcua_scan"),
    type: OPCUA.Device.SCAN_TYPE,
    config: {},
  });
  const { result } = await renderModalOpener(
    OPCUA.Server.useConnectModal,
    [{ rack: rack.key }],
    { client },
  );
  const endpoint = await screen.findByPlaceholderText("opc.tcp://localhost:4840");
  fireEvent.change(endpoint, { target: { value: "opc.tcp://plc:4840" } });
  return { scan, result };
};

describe("OPCUA.Server.useConnectModal", () => {
  it("should create the server once the Driver connects to it", async () => {
    const { scan, result } = await openOnRunningRack();
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSaveTrigger();
    const cmd = await answered;
    expect(cmd.args).toMatchObject({
      server_connection: {
        endpoint: "opc.tcp://plc:4840",
        auth: { type: "anonymous" },
      },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.endpoint).toBe("opc.tcp://plc:4840");
  });

  it("should not create the server when the Driver fails to connect", async () => {
    const { scan } = await openOnRunningRack();
    const name = uniqueName("opcua_server");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: name } });
    const { answered } = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to server",
    });
    pressSaveTrigger();
    await answered;
    await screen.findByText("Failed to connect to server");
    expect(
      await client.opcua.servers.retrieve({ where: { name: { eq: name } } }),
    ).toEqual([]);
  });

  it("should read a request timeout typed alone as seconds", async () => {
    const { scan, result } = await openOnRunningRack();
    const field = screen.getByDisplayValue("5s");
    fireEvent.focus(field);
    fireEvent.change(field, { target: { value: "10" } });
    fireEvent.blur(field);
    await screen.findByDisplayValue("10s");
    const { answered } = await answerNextCommand(client, scan, TEST_CONNECTION);
    pressSaveTrigger();
    await answered;
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.opcua.servers.retrieve({ key });
    expect(server.connection.clientTimeout).toEqual(
      Number(TimeSpan.seconds(10).valueOf()),
    );
  });
});
