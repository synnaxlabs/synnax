// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createIdentifier, createMaster } from "@/feature/ethercat/testutil";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { RTSP } from "@/feature/rtsp";
import { Sift } from "@/feature/sift";
import { createAPIKey } from "@/feature/sift/testutil";

const client = createTestClient();

interface Scanner {
  hasConfiguredDevice: (client: Synnax, rack: rack.Key) => Promise<boolean>;
}

// The Core keeps a Kafka, Logix, MQTT, RTSP, or Sift record off a rack that does not run
// its integration.
const createRack = async (): Promise<rack.Key> =>
  (
    await client.racks.create({
      name: uniqueName("rack"),
      integrations: ["kafka", "logix", "mqtt", "rtsp", "sift"],
    })
  ).key;

describe.each<[string, Scanner, (rack: rack.Key) => Promise<unknown>]>([
  [
    "HTTP",
    HTTP.Device.SCANNER,
    async (rack) =>
      await client.http.servers.create({
        rack,
        name: uniqueName("http_server"),
        address: { host: "plc.local" },
      }),
  ],
  [
    "Kafka",
    Kafka.Cluster.SCANNER,
    async (rack) =>
      await client.kafka.clusters.create({
        rack,
        name: uniqueName("kafka_cluster"),
        brokers: [{ host: "localhost", port: 9092 }],
      }),
  ],
  [
    "Logix",
    Logix.Controller.SCANNER,
    async (rack) => await createController(client, { rack }),
  ],
  [
    "Modbus",
    Modbus.Device.SCANNER,
    async (rack) =>
      await client.modbus.servers.create({
        rack,
        name: uniqueName("plc"),
        connection: { transport: "tcp", address: { host: "127.0.0.1", port: 502 } },
      }),
  ],
  [
    "MQTT",
    MQTT.Broker.SCANNER,
    async (rack) =>
      await client.mqtt.brokers.create({
        rack,
        name: uniqueName("mqtt_broker"),
        address: { host: "localhost", port: 1883 },
      }),
  ],
  [
    "RTSP",
    RTSP.Camera.SCANNER,
    async (rack) =>
      await client.rtsp.cameras.create({
        rack,
        name: uniqueName("rtsp_camera"),
        address: { host: "camera.local" },
      }),
  ],
  [
    "Sift",
    Sift.Environment.SCANNER,
    async (rack) =>
      await client.sift.environments.create({
        rack,
        name: uniqueName("sift_env"),
        address: { host: "api.siftstack.com" },
        apiKey: (await createAPIKey(client)).key,
      }),
  ],
])("%s scanner", (_, scanner, create) => {
  it("should find a rack that holds a record", async () => {
    const r = await createRack();
    await create(r);
    expect(await scanner.hasConfiguredDevice(client, r)).toBe(true);
  });

  it("should not find a rack whose records are all on other racks", async () => {
    const r = await createRack();
    await create(await createRack());
    expect(await scanner.hasConfiguredDevice(client, r)).toBe(false);
  });
});

describe("EtherCAT scanner", () => {
  const createSlave = async (rack: rack.Key, identifier: string): Promise<void> => {
    const master = await createMaster(client, rack);
    await client.ethercat.slaves.create({
      rack,
      master: master.key,
      name: uniqueName("ethercat_slave"),
      serial: 1,
      vendorId: 2,
      productCode: 203304018,
      revision: 1,
      identifier,
    });
  };

  it("should find a rack with a slave that has an identifier", async () => {
    const r = await createRack();
    await createSlave(r, createIdentifier());
    expect(await EtherCAT.Device.SCANNER.hasConfiguredDevice(client, r)).toBe(true);
  });

  it("should not find a rack whose only slave has no identifier", async () => {
    const r = await createRack();
    await createSlave(r, "");
    expect(await EtherCAT.Device.SCANNER.hasConfiguredDevice(client, r)).toBe(false);
  });

  it("should not find a rack whose configured slave is on another rack", async () => {
    const r = await createRack();
    await createSlave(await createRack(), createIdentifier());
    expect(await EtherCAT.Device.SCANNER.hasConfiguredDevice(client, r)).toBe(false);
  });
});
