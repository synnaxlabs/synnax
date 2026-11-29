// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type Synnax } from "@synnaxlabs/client";
import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { id, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { CaptureStatuses, createConsoleWrapper } from "@/testutil";

const client = createTestClient();
// Writes devices as the Driver does, so the client under test receives them from the
// change stream.
const driver = createTestClient();

const Listener = (): null => {
  NI.Device.useListenForChanges();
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

describe("NI.Device.useListenForChanges", async () => {
  const rack = await driver.racks.create({ name: uniqueName("ni_rack") });
  const create = async (model: string, identifier: string, writer = driver) =>
    await writer.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      model,
      identifier,
    });

  it("should notify once when an unconfigured device connects", async () => {
    const { statuses } = await renderListener();
    const model = uniqueName("model");
    const dev = await create(model, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${model} connected`)).toBeDefined(),
    );
    await driver.ni.devices.update(dev.key, {
      ...ni.device.configurationZ.parse(dev),
      name: uniqueName("renamed"),
      group: "configuration",
    });
    const other = uniqueName("model");
    await create(other, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    const first = statuses().find((s) => s.message === `${model} connected`);
    expect(first?.count).toBe(1);
    expect(first?.name).toBe(dev.name);
  });

  it("should not notify for a device that a fetch reads into the cache", async () => {
    const model = uniqueName("model");
    const dev = await create(model, "");
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.ni.devices.retrieve({ key: dev.key });
    const other = uniqueName("model");
    await create(other, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("should not notify for a stream edit of a device that a fetch read", async () => {
    const model = uniqueName("model");
    const dev = await create(model, "");
    const fresh = createTestClient();
    const { statuses } = await renderListener(fresh);
    await fresh.ni.devices.retrieve({ key: dev.key });
    await driver.ni.devices.update(dev.key, {
      ...ni.device.configurationZ.parse(dev),
      name: uniqueName("renamed"),
      group: "configuration",
    });
    const other = uniqueName("model");
    await create(other, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("should not notify for a device that this client writes", async () => {
    const { statuses } = await renderListener();
    const model = uniqueName("model");
    await create(model, "", client);
    const other = uniqueName("model");
    await create(other, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${other} connected`)).toBeDefined(),
    );
    expect(statuses().find((s) => s.message === `${model} connected`)).toBeUndefined();
  });

  it("should not notify for a device that has an identifier", async () => {
    const { statuses } = await renderListener();
    const configured = uniqueName("model");
    await create(configured, "dev1");
    const model = uniqueName("model");
    await create(model, "");
    await waitFor(() =>
      expect(statuses().find((s) => s.message === `${model} connected`)).toBeDefined(),
    );
    expect(
      statuses().find((s) => s.message === `${configured} connected`),
    ).toBeUndefined();
  });

  describe("NOTIFICATION_RULE.inUse", () => {
    it("should count a device with an identifier as in use", async () => {
      const dev = await create(uniqueName("model"), "dev1");
      expect(await NI.Device.NOTIFICATION_RULE.inUse?.({ client, key: dev.key })).toBe(
        true,
      );
    });

    it("should not count a device without an identifier as in use", async () => {
      const dev = await create(uniqueName("model"), "");
      expect(await NI.Device.NOTIFICATION_RULE.inUse?.({ client, key: dev.key })).toBe(
        false,
      );
    });

    it("should not count a missing device as in use", async () => {
      expect(
        await NI.Device.NOTIFICATION_RULE.inUse?.({ client, key: uuid.create() }),
      ).toBe(false);
    });
  });
});
