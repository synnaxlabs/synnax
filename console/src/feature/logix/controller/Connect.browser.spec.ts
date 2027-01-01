// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { Device } from "@/platform/device";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { answerNextCommand, commitFieldInput } from "@/platform/task/testutil";

const client = createTestClient();

const TEST_CONNECTION = { type: Device.TEST_CONNECTION_COMMAND_TYPE };

/** Creates a running rack with a Logix scan task. */
const createScanRack = async () => {
  const rack = await createRunningRack(client, "logix");
  const scan = await createScanTask(client, {
    type: Logix.Controller.SCANNER.scanType,
    rack: rack.key,
  });
  return { rack, scan };
};

const createStored = async () => {
  const { rack, scan } = await createScanRack();
  const controller = await createController(client, { rack: rack.key, path: "1,2" });
  return { controller, scan };
};

const fill = async (name: string, host: string): Promise<void> => {
  fireEvent.change(await screen.findByPlaceholderText("Controller name"), {
    target: { value: name },
  });
  fireEvent.change(screen.getByLabelText(/^Host/), { target: { value: host } });
};

describe("Logix.Controller.useConnectModal", () => {
  it("should test the connection, then create the controller", async () => {
    const { rack, scan } = await createScanRack();
    const { result } = await renderModalOpener(
      Logix.Controller.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    const name = uniqueName("controller");
    await fill(name, " plc.local\n");
    fireEvent.change(screen.getByDisplayValue("1,0"), { target: { value: "1, 3" } });
    const { args } = await submitAndPassTest(client, scan);
    expect(args).toEqual({ address: { host: "plc.local" }, path: "1,3" });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a controller");
    expect(await client.logix.controllers.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address: { host: "plc.local" },
      path: "1,3",
    });
  });

  it("should not save a controller that the Driver does not reach", async () => {
    const { rack, scan } = await createScanRack();
    await renderModalOpener(Logix.Controller.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    const name = uniqueName("unreachable");
    await fill(name, "unreachable.local");
    const { answered } = await answerNextCommand(client, scan, {
      ...TEST_CONNECTION,
      variant: "error",
      message: "Failed to connect to device",
    });
    pressSubmit();
    await answered;
    await screen.findByText("Failed to connect to device");
    expect(
      await client.logix.controllers.retrieve({ where: { name: { eq: name } } }),
    ).toEqual([]);
  });

  it("should write only the changed fields of a stored controller", async () => {
    const { controller, scan } = await createStored();
    const { result } = await renderModalOpener(
      Logix.Controller.useConnectModal,
      [{ deviceKey: controller.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("127.0.0.1"), {
      target: { value: "10.0.0.7" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().logix.controllers.dispatch(
      controller.key,
      logix.controller.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(controller.key);
    expect(
      await client.logix.controllers.retrieve({ key: controller.key }),
    ).toMatchObject({
      name: renamed,
      address: { host: "10.0.0.7", port: 44818 },
      path: "1,2",
    });
  });

  it("should store no port when the port is cleared", async () => {
    const { controller, scan } = await createStored();
    const { result } = await renderModalOpener(
      Logix.Controller.useConnectModal,
      [{ deviceKey: controller.key }],
      { client },
    );
    commitFieldInput(await screen.findByDisplayValue<HTMLInputElement>("44818"), "");
    // An empty port shows the port that the Driver takes.
    expect(await screen.findByPlaceholderText("44818")).toBeTruthy();
    await submitAndPassTest(client, scan);
    expect(await result()).toBe(controller.key);
    const { address } = await client.logix.controllers.retrieve({
      key: controller.key,
    });
    expect(address).toEqual({ host: "127.0.0.1" });
  });

  it("should show that a blank host is required at its input", async () => {
    const { rack } = await createScanRack();
    await renderModalOpener(Logix.Controller.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await fill(uniqueName("controller"), "   ");
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });
});
