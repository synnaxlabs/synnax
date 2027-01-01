// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { secret, task } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { afterAll, describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { createSecret } from "@/platform/secret/testutil";
import { answerNextCommand } from "@/platform/task/testutil";

const client = createTestClient();

const TYPE = "http_scan";
const TIMEOUT = TimeSpan.seconds(5);

const createScanner = async (): Promise<{
  scanner: Device.Scanner;
  scan: task.Task;
}> => {
  const rack = await createRunningRack(client, "http");
  const name = uniqueName("scan");
  const scan = await rack.createTask({ name, type: TYPE, config: {} });
  return { scanner: { type: TYPE, rack: rack.key }, scan };
};

const secrets: secret.Key[] = [];
afterAll(async () => await client.secrets.delete(secrets));

describe("sendScanCommand", () => {
  it("should send the args and return the reply, a failure included", async () => {
    const { scanner, scan } = await createScanner();
    const { answered } = await answerNextCommand(client, scan, {
      variant: "error",
      message: "Failed to browse",
    });
    const res = await Device.sendScanCommand(client, scanner, {
      type: "browse",
      args: { path: "1,0" },
      timeout: TIMEOUT,
    });
    expect(await answered).toMatchObject({ type: "browse", args: { path: "1,0" } });
    expect(res).toMatchObject({ variant: "error", message: "Failed to browse" });
  });

  it("should replace the args with a grant when the command reads a secret", async () => {
    const { scanner, scan } = await createScanner();
    const { key } = await createSecret(client, secrets);
    const { answered } = await answerNextCommand(client, scan);
    await Device.sendScanCommand(client, scanner, {
      type: "browse",
      args: { path: "1,0" },
      timeout: TIMEOUT,
      sources: { secrets: [key, undefined] },
    });
    expect((await answered).args).toEqual({ grant: expect.any(String) });
  });

  it("should say to restart or update a Driver that has no scan task", async () => {
    const rack = await createRunningRack(client, "http");
    await expect(
      Device.sendScanCommand(
        client,
        { type: TYPE, rack: rack.key },
        { type: "browse", args: {}, timeout: TIMEOUT },
      ),
    ).rejects.toThrow("The Driver cannot do this yet. Restart it, or update it");
  });
});

describe("testConnection", () => {
  const args = { address: { host: "10.0.0.1" } };

  it("should resolve when the scan task connects", async () => {
    const { scanner, scan } = await createScanner();
    const { answered } = await answerNextCommand(client, scan);
    await Device.testConnection(client, scanner, { args, timeout: TIMEOUT });
    expect(await answered).toMatchObject({ type: "test_connection", args });
  });

  it("should throw the reason that the connection fails", async () => {
    const { scanner, scan } = await createScanner();
    await answerNextCommand(client, scan, {
      variant: "error",
      message: "Failed to connect to server",
      description: "The server refused the connection.",
    });
    await expect(
      Device.testConnection(client, scanner, { args, timeout: TIMEOUT }),
    ).rejects.toMatchObject({
      message: "Failed to connect to server",
      description: "The server refused the connection.",
    });
  });
});

describe("testDevice", () => {
  const address = { host: "10.0.0.7", port: 5030 };

  it("should test a new device with no key", async () => {
    const { scanner, scan } = await createScanner();
    const { answered } = await answerNextCommand(client, scan);
    const device = { name: "Stand 3 PLC", rack: scanner.rack, address };
    await Device.testDevice(client, TYPE, { key: "", ...device });
    expect(await answered).toMatchObject({ type: "test_connection", args: { device } });
    expect((await answered).args?.device).not.toHaveProperty("key");
  });

  it("should test a stored device with its key and no status", async () => {
    const { scanner, scan } = await createScanner();
    const { answered } = await answerNextCommand(client, scan);
    const device = { key: "stored", rack: scanner.rack, address };
    await Device.testDevice(client, TYPE, {
      ...device,
      status: { message: "Connected" },
    });
    expect((await answered).args).toEqual({ device });
  });

  it("should send a grant when the connection reads a secret", async () => {
    const { scanner, scan } = await createScanner();
    const { key } = await createSecret(client, secrets);
    const { answered } = await answerNextCommand(client, scan);
    const device = { key: "", rack: scanner.rack, address };
    await Device.testDevice(client, TYPE, device, { secrets: [key] });
    expect((await answered).args).toEqual({ grant: expect.any(String) });
  });

  it("should throw the reason that the connection fails", async () => {
    const { scanner, scan } = await createScanner();
    const failure = {
      message: "Failed to connect to server",
      description: "The server refused the connection.",
    };
    await answerNextCommand(client, scan, { variant: "error", ...failure });
    const device = { key: "", rack: scanner.rack, address };
    await expect(Device.testDevice(client, TYPE, device)).rejects.toMatchObject(
      failure,
    );
  });
});
