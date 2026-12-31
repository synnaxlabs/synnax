// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import type { role } from "@/access/role";
import type { ethercat } from "@/ethercat";
import { ValidationError } from "@/index";
import type { project } from "@/project";
import type { query } from "@/query";
import type { rack } from "@/rack";
import type { secret } from "@/secret";
import { CERTIFICATE, createTestClient } from "@/testutil";

const client = createTestClient();

type Create = (name: string, opts?: query.NameOptions) => Promise<{ name: string }>;

let proj: project.Key;
let holder: role.Key;
let rackKey: rack.Key;
let master: ethercat.master.Key;
let apiKey: secret.Key;
beforeAll(async () => {
  proj = (await client.projects.create({ name: `Stand 3 ${id.create()}` })).key;
  holder = (await client.access.roles.create({ name: `Holder ${id.create()}` })).key;
  rackKey = (
    await client.racks.create({
      name: `Rack ${id.create()}`,
      integrations: ["kafka", "logix", "mqtt", "rtsp", "sift"],
    })
  ).key;
  master = (
    await client.ethercat.masters.create({
      name: `Bus ${id.create()}`,
      rack: rackKey,
      interface: id.create(),
    })
  ).key;
  apiKey = (
    await client.secrets.create({
      name: `Sift API key ${id.create()}`,
      source: "stored",
      value: "abc",
    })
  ).key;
});

const CREATES: Record<string, Create> = {
  "CAN bus": async (name, opts) =>
    await client.can.buses.create(
      {
        name,
        rack: rackKey,
        adapter: { backend: "socketcan", interface: "can0" },
      },
      opts,
    ),
  certificate: async (name, opts) =>
    await client.certificates.create(
      { name, source: "stored", pem: CERTIFICATE.pem },
      opts,
    ),
  color: async (name, opts) =>
    await client.colors.create({ name, light: "#0000FF" }, opts),
  enumeration: async (name, opts) =>
    await client.enumerations.create({ name, project: proj }, opts),
  "EtherCAT master": async (name, opts) =>
    await client.ethercat.masters.create(
      { name, rack: rackKey, interface: id.create() },
      opts,
    ),
  "EtherCAT slave": async (name, opts) =>
    await client.ethercat.slaves.create(
      {
        name,
        rack: rackKey,
        master,
        serial: 1,
        vendorID: 2,
        productCode: 203304018,
        revision: 1,
      },
      opts,
    ),
  "HTTP server": async (name, opts) =>
    await client.http.servers.create(
      { name, rack: rackKey, address: { host: "weather.example.com" } },
      opts,
    ),
  icd: async (name, opts) =>
    await client.icds.create({ name, project: proj, messages: [] }, opts),
  "Kafka cluster": async (name, opts) =>
    await client.kafka.clusters.create(
      { name, rack: rackKey, brokers: [{ host: "kafka.example.com" }] },
      opts,
    ),
  label: async (name, opts) =>
    await client.labels.create(
      { name, color: { type: "fixed", value: "#0000FF" } },
      opts,
    ),
  "LabJack device": async (name, opts) =>
    await client.labjack.devices.create(
      {
        name,
        rack: rackKey,
        serial: Math.floor(Math.random() * 0xfffffffe) + 1,
        connection: "LJM_ctUSB",
        model: "t7",
      },
      opts,
    ),
  "Logix controller": async (name, opts) =>
    await client.logix.controllers.create(
      { name, rack: rackKey, address: { host: "plc.example.com" } },
      opts,
    ),
  lineplot: async (name, opts) =>
    await client.linePlots.create({ name, project: proj }, opts),
  log: async (name, opts) => await client.logs.create({ name, project: proj }, opts),
  "Modbus server": async (name, opts) =>
    await client.modbus.servers.create(
      {
        name,
        rack: rackKey,
        connection: { transport: "tcp", address: { host: "10.0.0.2", port: 502 } },
      },
      opts,
    ),
  "MQTT broker": async (name, opts) =>
    await client.mqtt.brokers.create(
      { name, rack: rackKey, address: { host: "mqtt.example.com" } },
      opts,
    ),
  "NI chassis": async (name, opts) =>
    await client.ni.chassis.create(
      { name, rack: rackKey, resourceName: id.create(), model: "PXIe-1083" },
      opts,
    ),
  "NI device": async (name, opts) =>
    await client.ni.devices.create(
      { name, rack: rackKey, resourceName: id.create(), model: "PXIe-4300" },
      opts,
    ),
  "OPC UA server": async (name, opts) =>
    await client.opcua.servers.create(
      {
        name,
        rack: rackKey,
        connection: { endpoint: "opc.tcp://10.0.0.2:4840" },
      },
      opts,
    ),
  panel: async (name, opts) =>
    await client.panels.create({ name, project: proj }, opts),
  policy: async (name, opts) =>
    await client.access.policies.create(
      { name, role: holder, objects: [], actions: ["retrieve"] },
      opts,
    ),
  project: async (name, opts) => await client.projects.create({ name }, opts),
  "RTSP camera": async (name, opts) =>
    await client.rtsp.cameras.create(
      { name, rack: rackKey, address: { host: "camera.example.com" } },
      opts,
    ),
  role: async (name, opts) => await client.access.roles.create({ name }, opts),
  scale: async (name, opts) =>
    await client.scales.create(
      { name, curve: { type: "linear" }, project: proj },
      opts,
    ),
  schematic: async (name, opts) =>
    await client.schematics.create({ name, project: proj }, opts),
  secret: async (name, opts) =>
    await client.secrets.create({ name, source: "stored", value: "abc" }, opts),
  "serial port": async (name, opts) =>
    await client.serial.ports.create(
      { name, rack: rackKey, path: "/dev/ttyUSB0", line: { baudRate: 9600 } },
      opts,
    ),
  "Sift environment": async (name, opts) =>
    await client.sift.environments.create(
      { name, rack: rackKey, address: { host: "api.siftstack.com" }, apiKey },
      opts,
    ),
  symbol: async (name, opts) =>
    await client.schematics.symbols.create(
      { name, data: { drawing: { type: "svg", markup: "<svg></svg>" } } },
      opts,
    ),
  table: async (name, opts) =>
    await client.tables.create({ name, project: proj }, opts),
  task: async (name, opts) =>
    await client.tasks.create(
      { name, type: "labjack_read", config: {} },
      undefined,
      opts,
    ),
  "TCP server": async (name, opts) =>
    await client.tcp.servers.create(
      { name, rack: rackKey, address: { host: "10.0.0.2", port: 502 } },
      opts,
    ),
  "text style": async (name, opts) =>
    await client.textStyles.create(
      { name, size: 14, weight: 400, project: proj },
      opts,
    ),
  "UDP socket": async (name, opts) =>
    await client.udp.sockets.create(
      {
        name,
        rack: rackKey,
        local: { host: "0.0.0.0", port: 5000 },
        remote: { host: "10.0.0.2", port: 5001 },
      },
      opts,
    ),
  video: async (name, opts) =>
    await client.videos.create({ name, project: proj }, opts),
  "WebSocket server": async (name, opts) =>
    await client.websocket.servers.create(
      { name, rack: rackKey, address: { host: "feed.example.com" } },
      opts,
    ),
};

describe.each(Object.entries(CREATES))("the name of a new %s", (_, create) => {
  it("should refuse a name that is taken", async () => {
    const name = `Fridge ${id.create()}`;
    await create(name);
    await expect(create(name)).rejects.toSatisfy(ValidationError.matches);
  });

  it("should number a name that is taken with renameIfTaken", async () => {
    const name = `Fridge ${id.create()}`;
    await create(name, { renameIfTaken: true });
    const second = await create(name, { renameIfTaken: true });
    expect(second.name).toBe(`${name} (1)`);
  });
});
