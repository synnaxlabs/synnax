// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device, type Synnax } from "@synnaxlabs/client";
import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { createTestDevice } from "@/platform/device/testutil";
import { CaptureStatuses, createConsoleWrapper } from "@/testutil";

const client = createTestClient();
// Writes devices as the Driver does, so the client under test receives them from the
// change stream.
const driver = createTestClient();

const Listener = (): null => {
  Device.useListenForChanges();
  return null;
};

const renderListener = async (
  listening: Synnax = client,
): Promise<{
  statuses: () => Status.NotificationSpec[];
}> => {
  const { wrapper } = await createConsoleWrapper({ client: listening });
  let latest: Status.NotificationSpec[] = [];
  render(
    <>
      <Listener />
      <CaptureStatuses onStatuses={(s) => (latest = s)} />
    </>,
    { wrapper },
  );
  await waitForStreamLive(listening.connection);
  return { statuses: () => latest };
};

describe("device/useListenForChanges", () => {
  it("notifies once when a new unconfigured device connects", async () => {
    const { statuses } = await renderListener();
    const model = uniqueName("model");
    const dev = await createTestDevice(driver, { configured: false, model });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${model} connected`)).toBeDefined(),
    );
    await driver.devices.dispatch(
      dev.key,
      device.set({ path: ["location"], value: uniqueName("location") }),
    );
    const other = uniqueName("model");
    await createTestDevice(driver, { configured: false, model: other });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    const first = statuses().find((s) => s.message === `${model} connected`);
    expect(first?.count).toBe(1);
    expect(first?.name).toBe(dev.name);
  });

  it("names a model by the name that its integration gives it", async () => {
    const { statuses } = await renderListener();
    const rack = await driver.racks.create({ name: uniqueName("rack") });
    await createTestDevice(driver, {
      configured: false,
      rack: rack.key,
      make: "ethercat",
      model: "slave",
    });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === "Module connected")).toBeDefined(),
    );
  });

  it("does not notify for a device that a fetch reads into the cache", async () => {
    const model = uniqueName("model");
    const dev = await createTestDevice(driver, { configured: false, model });
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.devices.retrieve({ key: dev.key });
    const other = uniqueName("model");
    await createTestDevice(driver, { configured: false, model: other });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("does not notify for a stream edit of a device that a fetch read", async () => {
    const model = uniqueName("model");
    const dev = await createTestDevice(driver, { configured: false, model });
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.devices.retrieve({ key: dev.key });
    await driver.devices.dispatch(
      dev.key,
      device.set({ path: ["location"], value: uniqueName("location") }),
    );
    const other = uniqueName("model");
    await createTestDevice(driver, { configured: false, model: other });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("does not notify for a device that this client writes", async () => {
    const { statuses } = await renderListener();
    const model = uniqueName("model");
    await createTestDevice(client, { configured: false, model });
    const other = uniqueName("model");
    await createTestDevice(driver, { configured: false, model: other });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("does not notify for devices that are already configured", async () => {
    const { statuses } = await renderListener();
    const configuredModel = uniqueName("model");
    await createTestDevice(driver, { configured: true, model: configuredModel });
    const model = uniqueName("model");
    await createTestDevice(driver, { configured: false, model });
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${model} connected`)).toBeDefined(),
    );
    expect(
      statuses().find((s) => s.message === `${configuredModel} connected`),
    ).toBeUndefined();
  });
});
