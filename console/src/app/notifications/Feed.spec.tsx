// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer as createNetServer } from "node:net";

import {
  can,
  labjack,
  link,
  type rack,
  type resource,
  rtsp,
  serial,
  task,
  tcp,
  udp,
} from "@synnaxlabs/client";
import {
  createSeverableProxy,
  createTestClient,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import { Notifications } from "@/app/notifications";
import { createCalculation } from "@/feature/channel/testutil";
import { CoreLink } from "@/feature/core-link";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { MQTT } from "@/feature/mqtt";
import { OPCUA } from "@/feature/opcua";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { Sift } from "@/feature/sift";
import { createServer } from "@/feature/tcp/testutil";
import { createWaitingLink, deleteMade } from "@/platform/core-link/testutil";
import { createFileRack } from "@/platform/file-browser/testutil";
import {
  settleWrites,
  UncappedFeed,
  writeStatus,
} from "@/platform/notifications/testutil";
import { createServerPanel } from "@/platform/panel/testutil";
import { createTaskStatus } from "@/platform/task/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, type TestStore } from "@/testutil";

const client = createTestClient();

const Forward = (): ReactElement => {
  Notifications.useForward();
  return <UncappedFeed />;
};

const renderForward = async (): Promise<TestStore> => {
  await waitForStreamLive(client.connection);
  const { wrapper, store } = await createConsoleWrapper({ client });
  render(<Forward />, { wrapper });
  return store;
};

const reply = async (tsk: task.Task): Promise<string> => {
  const { message } = await client.statuses.set(
    createTaskStatus({
      variant: "error",
      message: uniqueName("reply"),
      owner: task.resourceID(tsk.key),
      details: { cmd: uniqueName("cmd"), rack: tsk.rack },
    }),
  );
  return message;
};

const createScanner = async (serverConnected: boolean): Promise<task.Task> => {
  const r = await client.racks.create({ name: uniqueName("rack") });
  if (serverConnected)
    await client.opcua.servers.create({
      rack: r.key,
      name: uniqueName("opc_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
  return await r.createTask({
    name: uniqueName("scanner"),
    type: OPCUA.Device.SCAN_TYPE,
    config: {},
    internal: true,
  });
};

describe("Notifications.useForward", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should notify a scanner error only with a server on its rack", async () => {
    const unused = await createScanner(false);
    const used = await createScanner(true);
    await renderForward();
    const unusedMessage = await writeStatus(
      client,
      task.resourceID(unused.key),
      "error",
    );
    const usedMessage = await writeStatus(client, task.resourceID(used.key), "error");
    await screen.findByText(usedMessage);
    expect(screen.queryByText(unusedMessage)).toBeNull();
  });

  it("should not notify a reply of the file browser", async () => {
    const { rack, browser } = await createFileRack(client);
    const other = await rack.createTask({
      name: uniqueName("task"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    await renderForward();
    const browserMessage = await reply(browser);
    await screen.findByText(await reply(other));
    expect(screen.queryByText(browserMessage)).toBeNull();
  });

  /** Renders the forwarder with the current window showing the tab of a task. */
  const renderShown = async (focused: boolean) => {
    vi.spyOn(document, "hasFocus").mockReturnValue(focused);
    const r = await client.racks.create({ name: uniqueName("rack") });
    const create = async (): Promise<task.Task> =>
      await r.createTask({ name: uniqueName("task"), type: "opc_read", config: {} });
    const shown = await create();
    const other = await create();
    const tabKey = uuid.create();
    const { key } = await createServerPanel(client, {
      variant: "leaf",
      tabs: [
        { variant: "resource", key: tabKey, resource: task.resourceID(shown.key) },
      ],
    });
    const store = await renderForward();
    act(() => {
      store.dispatch(Session.Panel.select({ key }));
      store.dispatch(
        Session.Panel.internalSelectTab({ key, tabKey, otherTabKeys: [] }),
      );
    });
    return { shown, other };
  };

  // The footer of the task form shows the reply, so a toast would cover it.
  it("should not notify a reply of a task that a focused window shows", async () => {
    const { shown, other } = await renderShown(true);
    const shownMessage = await reply(shown);
    await screen.findByText(await reply(other));
    expect(screen.queryByText(shownMessage)).toBeNull();
  });

  it("should notify a reply of a task that an unfocused window shows", async () => {
    const { shown } = await renderShown(false);
    expect(await screen.findByText(await reply(shown))).toBeTruthy();
  });

  // Each dialog that sends a command to these scanners shows the reply in place.
  it.each([
    ["CAN", can.SCAN_TYPE, async () => {}],
    [
      "HTTP",
      HTTP.Device.SCAN_TYPE,
      async (rack: rack.Key) =>
        await client.http.servers.create({
          rack,
          name: uniqueName("http_server"),
          address: { host: "plc.local" },
        }),
    ],
    [
      "Kafka",
      Kafka.Cluster.SCAN_TYPE,
      async (rack: rack.Key) =>
        await client.kafka.clusters.create({
          rack,
          name: uniqueName("kafka_cluster"),
          brokers: [{ host: "localhost", port: 9092 }],
        }),
    ],
    ["MQTT", MQTT.Broker.SCAN_TYPE, async () => {}],
    ["Serial", serial.SCAN_TYPE, async () => {}],
  ])("should not notify a reply of the %s scanner", async (_, scanType, connect) => {
    const r = await client.racks.create({
      name: uniqueName("rack"),
      integrations: ["kafka"],
    });
    await connect(r.key);
    const create = async (type: string, internal: boolean): Promise<task.Task> =>
      await r.createTask({ name: uniqueName("task"), type, config: {}, internal });
    const scanner = await create(scanType, true);
    const other = await create("opc_read", false);
    await renderForward();
    const scannerMessage = await reply(scanner);
    await screen.findByText(await reply(other));
    expect(screen.queryByText(scannerMessage)).toBeNull();
  });

  // The Core writes "Calculation running" when a calculation recovers.
  it("should notify a calculation status only when it is a problem", async () => {
    const owner = await createCalculation(client);
    await renderForward();
    const running = await writeStatus(client, owner, "success");
    await settleWrites(client);
    expect(screen.queryByText(running)).toBeNull();
    expect(
      await screen.findByText(await writeStatus(client, owner, "error")),
    ).toBeTruthy();
  });

  it("should notify a UDP socket warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const s = await client.udp.sockets.create({
      rack: r.key,
      name: uniqueName("socket"),
      local: { port: 5032 },
    });
    await settleWrites(client);
    expect(screen.queryByText("Connection not monitored")).toBeNull();
    const message = await writeStatus(client, udp.socket.resourceID(s.key), "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify a TCP server warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const s = await createServer(client, r.key);
    await settleWrites(client);
    const message = await writeStatus(client, tcp.server.resourceID(s.key), "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify a CAN bus warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const b = await client.can.buses.create({
      rack: r.key,
      name: uniqueName("bus"),
      adapter: { backend: "socketcan", interface: "can0" },
    });
    await settleWrites(client);
    const message = await writeStatus(client, can.bus.resourceID(b.key), "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify an RTSP camera warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const r = await client.racks.create({
      name: uniqueName("rack"),
      integrations: ["rtsp"],
    });
    const c = await client.rtsp.cameras.create({
      rack: r.key,
      name: uniqueName("camera"),
      address: { host: "camera.local" },
    });
    await settleWrites(client);
    expect(screen.queryByText("Waiting for the Driver")).toBeNull();
    const message = await writeStatus(client, rtsp.camera.resourceID(c.key), "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify a configured LabJack device warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const dev = await client.labjack.devices.create({
      rack: r.key,
      name: uniqueName("device"),
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: "dev1",
    });
    await settleWrites(client);
    expect(screen.queryByText("Waiting for the Driver")).toBeNull();
    const owner = labjack.device.resourceID(dev.key);
    const message = await writeStatus(client, owner, "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify a serial port warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    const r = await createPortRack(client);
    const port = await createPort(client, r.key);
    await renderForward();
    const owner = serial.port.resourceID(port.key);
    const message = await writeStatus(client, owner, "warning");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  it("should notify the Sift stream progress only on an error", async () => {
    await renderForward();
    const key = `${Sift.Task.PROGRESS_KEY_PREFIX}${uniqueName("task")}`;
    const write = async (variant: "info" | "error"): Promise<string> => {
      const { message } = await client.statuses.set({
        key,
        name: "",
        variant,
        message: uniqueName("progress"),
        time: TimeStamp.now(),
      });
      return message;
    };
    const progress = await write("info");
    await settleWrites(client);
    expect(screen.queryByText(progress)).toBeNull();
    expect(await screen.findByText(await write("error"))).toBeTruthy();
  });

  it("should notify a link only on a problem, and on a warning only after 5 s", async () => {
    const create = async (): Promise<resource.ID> =>
      link.resourceID((await createWaitingLink(client, uniqueName("Central"))).key);
    const [calm, slow, broken] = [await create(), await create(), await create()];
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const info = await writeStatus(client, calm, "info");
    const warning = await writeStatus(client, slow, "warning");
    const error = await writeStatus(client, broken, "error");
    expect(await screen.findByText(error)).toBeTruthy();
    expect(screen.queryByText(warning)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(warning)).toBeTruthy();
    expect(screen.queryByText(info)).toBeNull();
  });

  it("should notify one outage of a link once, however its reason changes", async () => {
    const { key } = await createWaitingLink(client, uniqueName("Central"));
    const message = uniqueName("Not connected");
    const report = async (
      variant: "warning" | "error" | "success",
      description: string,
      text: string = message,
    ): Promise<void> => {
      await client.statuses.set({
        owner: link.resourceID(key),
        name: "Central",
        variant,
        message: text,
        description,
        time: TimeStamp.now(),
      });
      await settleWrites(client);
    };
    const advance = (span: TimeSpan): void =>
      act(() => void vi.advanceTimersByTime(span.milliseconds));
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout", "Date", "Temporal"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    await report("warning", "The connection was lost.");
    advance(TimeSpan.seconds(5));
    expect(await screen.findByText(message)).toBeTruthy();
    advance(TimeSpan.seconds(7));
    await report("warning", "Nothing answers.");
    expect(screen.queryByText(message)).toBeNull();
    await report("error", "Nothing answers.");
    expect(screen.getByText(message)).toBeTruthy();
    advance(TimeSpan.seconds(7));
    await report("success", "");
    await report("error", "Nothing answers.");
    expect(screen.getByText(message)).toBeTruthy();
    const changed = uniqueName("Needs an update");
    await report("error", "Nothing answers.", changed);
    expect(screen.getByText(changed)).toBeTruthy();
  });

  it("should notify a link that is off, and again when the other Core refuses its key", async () => {
    const name = uniqueName("Central");
    const proxy = await createSeverableProxy();
    onTestFinished(async () => {
      await deleteMade(client, [name]);
      await proxy.close();
    });
    await proxy.sever();
    const advance = (span: TimeSpan): void =>
      act(() => void vi.advanceTimersByTime(span.milliseconds));
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout", "Date", "Temporal"],
      shouldAdvanceTime: true,
    });
    await renderForward();
    const { key: secret } = await client.secrets.create({
      name: `${name} API key`,
      source: "stored",
      value: "wrong",
    });
    const { key } = await client.links.create({
      name,
      route: {
        type: "dial",
        address: { host: "127.0.0.1", port: proxy.port },
        transport: { type: "plaintext" },
      },
      secret,
    });
    // The Core waits up to 10 s before it dials again.
    const reported = async (variant: string, description: RegExp): Promise<void> => {
      await waitFor(
        async () => {
          const { status } = await client.links.retrieve({ key, includeStatus: true });
          expect(status).toMatchObject({ variant, message: "Not connected" });
          expect(status?.description).toMatch(description);
        },
        { timeout: 20_000, interval: 200 },
      );
      await settleWrites(client);
    };

    await reported("warning", /cannot reach/);
    advance(TimeSpan.seconds(5));
    expect(screen.getAllByText(name)).toHaveLength(1);
    advance(TimeSpan.seconds(7));
    expect(screen.queryByText(name)).toBeNull();

    const hangsUp = createNetServer((socket) => socket.destroy());
    await new Promise<void>((resolve) =>
      hangsUp.listen(proxy.port, "127.0.0.1", resolve),
    );
    await reported("warning", /^(?!.*cannot reach)/);
    advance(TimeSpan.seconds(5));
    expect(screen.queryByText(name)).toBeNull();
    await new Promise((resolve) => hangsUp.close(resolve));

    await proxy.restore();
    await reported("error", /refused the API key/);
    expect(screen.getAllByText(name)).toHaveLength(1);
  }, 60_000);

  it.each([
    ["channels", CoreLink.Task.PROGRESS_KEY_PREFIX],
    ["ranges", CoreLink.Task.RANGES_PROGRESS_KEY_PREFIX],
  ])(
    "should notify the progress of a copy of %s only on an error",
    async (_, prefix) => {
      await renderForward();
      const key = `${prefix}${uniqueName("core")}`;
      const write = async (variant: "info" | "error"): Promise<string> => {
        const { message } = await client.statuses.set({
          key,
          name: "",
          variant,
          message: uniqueName("copied"),
          time: TimeStamp.now(),
        });
        return message;
      };
      const progress = await write("info");
      await settleWrites(client);
      expect(screen.queryByText(progress)).toBeNull();
      expect(await screen.findByText(await write("error"))).toBeTruthy();
    },
  );

  it.each([
    ["channels", CoreLink.Task.PROGRESS_KEY_PREFIX],
    ["ranges", CoreLink.Task.RANGES_PROGRESS_KEY_PREFIX],
  ])(
    "should notify a failed copy of %s again when only its reason changes",
    async (_, prefix) => {
      vi.useFakeTimers({
        toFake: ["setTimeout", "clearTimeout", "Date", "Temporal"],
        shouldAdvanceTime: true,
      });
      await renderForward();
      const key = `${prefix}${uniqueName("core")}`;
      const message = uniqueName("Copy failed");
      const report = async (description: string): Promise<void> => {
        await client.statuses.set({
          key,
          name: "",
          variant: "error",
          message,
          description,
          time: TimeStamp.now(),
        });
        await settleWrites(client);
      };
      await report("The disk is full.");
      expect(screen.getByText(message)).toBeTruthy();
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(7).milliseconds));
      expect(screen.queryByText(message)).toBeNull();
      await report("The channel is deleted.");
      expect(screen.getByText(message)).toBeTruthy();
    },
  );

  it("should notify a Sift upload only on an error", async () => {
    await renderForward();
    const key = `${Sift.Range.KEY_PREFIX}${uniqueName("upload")}`;
    const write = async (variant: "success" | "error"): Promise<string> => {
      const { message } = await client.statuses.set({
        key,
        name: "",
        variant,
        message: uniqueName("upload"),
        time: TimeStamp.now(),
      });
      return message;
    };
    const success = await write("success");
    await settleWrites(client);
    expect(screen.queryByText(success)).toBeNull();
    expect(await screen.findByText(await write("error"))).toBeTruthy();
  });

  it("should notify a Sift retry warning only after 5 s", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    // The Core deletes a progress status that no stream task has.
    const r = await client.racks.create({ name: uniqueName("rack") });
    const tsk = await r.createTask({
      name: uniqueName("task"),
      type: Sift.Task.STREAM_TYPE,
      config: {},
    });
    await renderForward();
    const { message } = await client.statuses.set({
      key: `${Sift.Task.PROGRESS_KEY_PREFIX}${tsk.key}`,
      name: tsk.name,
      variant: "warning",
      message: uniqueName("retrying"),
      time: TimeStamp.now(),
    });
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    expect(await screen.findByText(message)).toBeTruthy();
  });
});
