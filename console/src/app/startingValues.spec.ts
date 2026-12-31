// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  auth,
  can,
  http,
  kafka,
  labjack,
  lineplot,
  logix,
  modbus,
  mqtt,
  ni,
  opcua,
  rtsp,
  serial,
  sift,
  table,
  tcp,
  TimeStamp,
  websocket,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, narrow, uuid, zod } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { CAN } from "@/feature/can";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { RTSP } from "@/feature/rtsp";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { TCP } from "@/feature/tcp";
import { WebSocket } from "@/feature/websocket";
import { Expiry } from "@/platform/credential/apikey/expiry";
import { LinePlot } from "@/platform/lineplot";
import { Table } from "@/platform/table";
import { createProject, createProjectHarness } from "@/platform/testutil";

const isBlank = (value: unknown): boolean =>
  value == null || value === "" || value === 0 || value === false;

/** Whether value is a plain object, not an instance of a class such as TimeSpan. */
const isRecord = (value: unknown): boolean =>
  narrow.isObject(value) && Object.getPrototypeOf(value) === Object.prototype;

/**
 * Lists the paths where values set something that the schema does not: a value other
 * than the default, or a value that is not blank where the schema has no default. Skips
 * keys, which are generated, and literals, which select the member of a union.
 */
const differences = (
  schema: z.ZodType,
  values: unknown,
  path: string[] = [],
  parent: unknown = values,
): string[] =>
  Object.entries(parent as object).flatMap(([key, value]) => {
    if (key === "key") return [];
    const at = [...path, key];
    const field = zod.getFieldSchema(schema, at, { values, optional: true });
    if (field == null || zod.unwrap(field) instanceof z.ZodLiteral) return [];
    const { data } = field.safeParse(undefined);
    if (data !== undefined) return deep.equal(data, value) ? [] : [at.join(".")];
    if (Array.isArray(value) || isRecord(value))
      return differences(schema, values, at, value);
    return isBlank(value) ? [] : [at.join(".")];
  });

interface Case {
  schema: z.ZodType;
  values: unknown;
  /** Why a new record deliberately starts with another value, by path. */
  deliberate?: Record<string, string>;
}

const HARDWARE = ni.device.hardwareZ.parse({
  aiCurrentRanges: [{ lower: -0.02, upper: 0.02 }],
});

const aiChannel = (type: NI.Task.AIChannelType): NI.Task.AIChannel => {
  const channel = NI.Task.createAIChannel(type);
  const range =
    type === "ai_voltage"
      ? NI.Task.defaultAIVoltageRange()
      : NI.Task.defaultAIRange("ai_voltage", channel, HARDWARE);
  return range == null ? channel : ({ ...channel, range } as NI.Task.AIChannel);
};

const TEMPERATURE = { range: "0 to 1 °C is narrower than a real temperature" };

const DELIBERATE_AI: Partial<Record<NI.Task.AIChannelType, Record<string, string>>> = {
  ai_voltage: { range: "Most NI voltage inputs have a ±10 V range" },
  ai_current: { range: "The channel takes the widest range of its device" },
  ai_rtd: TEMPERATURE,
  ai_thermistor_iex: TEMPERATURE,
  ai_thermistor_vex: TEMPERATURE,
  ai_thermocouple: TEMPERATURE,
};

const STRING_LENGTH = {
  length: "The schema needs a length, so a channel starts at the shortest",
};

const CASES: Record<string, Case> = {
  "CAN bus": { schema: can.bus.busZ, values: CAN.Bus.INITIAL_VALUES },
  "HTTP server": { schema: http.server.serverZ, values: HTTP.Server.INITIAL_VALUES },
  "Kafka cluster": {
    schema: kafka.cluster.clusterZ,
    values: Kafka.Cluster.ZERO_FORM_VALUES,
  },
  "Logix controller": {
    schema: logix.controller.controllerZ,
    values: Logix.Controller.ZERO_FORM_VALUES,
  },
  "Modbus server": {
    schema: modbus.server.serverZ,
    values: Modbus.Server.INITIAL_VALUES,
    deliberate: { "connection.address.port": "The form shows the port of Modbus TCP" },
  },
  "Modbus RTU connection": {
    schema: modbus.server.connectionZ,
    values: Modbus.Server.INITIAL_CONNECTIONS.rtu,
  },
  "MQTT broker": { schema: mqtt.broker.brokerZ, values: MQTT.Broker.ZERO_FORM_VALUES },
  "OPC UA server": {
    schema: opcua.server.serverZ,
    values: OPCUA.Server.ZERO_FORM_VALUES,
    deliberate: { "connection.endpoint": "The user types only the host and the port" },
  },
  "RTSP camera": { schema: rtsp.camera.cameraZ, values: RTSP.Camera.ZERO_FORM_VALUES },
  "serial port": { schema: serial.port.portZ, values: Serial.Port.INITIAL_VALUES },
  "Sift environment": {
    schema: sift.environment.environmentZ,
    values: Sift.Environment.ZERO_FORM_VALUES,
  },
  "TCP server": { schema: tcp.server.serverZ, values: TCP.Server.INITIAL_VALUES },
  "WebSocket server": {
    schema: websocket.server.serverZ,
    values: WebSocket.Server.INITIAL_VALUES,
  },
  "API key expiry": {
    schema: auth.apiKey.expiryZ,
    values: Expiry.resolve(Expiry.preselect(null), TimeStamp.ZERO),
    deliberate: { value: "A key that expires in 90 days is safer than a longest one" },
  },
  "LabJack analog input": {
    schema: labjack.analogReadChannelZ,
    values: LabJack.Task.createReadChannel("analog"),
  },
  "Modbus holding register string": {
    schema: modbus.holdingRegisterStringReadChannelZ,
    values: Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register_string.parse({
      type: "holding_register_string",
    }),
    deliberate: STRING_LENGTH,
  },
  "Modbus input register string": {
    schema: modbus.inputRegisterStringReadChannelZ,
    values: Modbus.Task.READ_CHANNEL_SCHEMAS.input_register_string.parse({
      type: "input_register_string",
    }),
    deliberate: STRING_LENGTH,
  },
  ...Object.fromEntries(
    ni.device.AI_CHANNEL_TYPES.map((type) => [
      `NI ${type}`,
      {
        schema: ni.AI_CHANNEL_SCHEMAS[type],
        values: aiChannel(type),
        deliberate: DELIBERATE_AI[type],
      },
    ]),
  ),
  ...Object.fromEntries(
    ni.device.AO_CHANNEL_TYPES.map((type) => [
      `NI ${type}`,
      {
        schema: ni.AO_CHANNEL_SCHEMAS[type],
        values: NI.Task.createAOChannel(type),
        deliberate:
          type === "ao_func_gen"
            ? { frequency: "The schema needs a frequency above 0 Hz" }
            : undefined,
      },
    ]),
  ),
};

describe("starting values", () => {
  it.each(Object.entries(CASES))(
    "should start a new %s with the schema defaults",
    (_, { schema, values, deliberate = {} }) => {
      expect(differences(schema, values)).toEqual(Object.keys(deliberate));
    },
  );

  it("should start a new table with 2 rows and 2 columns, so it is not blank", async () => {
    const client = createTestClient();
    const { wrapper } = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => Table.useCreate(), { wrapper });
    const key = uuid.create();
    act(() => result.current({ key }));
    await waitFor(async () => {
      const { rows, columns } = await client.tables.retrieve(key);
      expect([rows.length, columns.length]).toEqual([2, 2]);
      expect(differences(table.tableZ, { rows, columns })).toEqual(["rows", "columns"]);
    });
  });

  it("should start a new line plot with the recent range, so it shows data", async () => {
    const client = createTestClient();
    const { wrapper } = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => LinePlot.useCreate(), { wrapper });
    const key = uuid.create();
    act(() => result.current({ key }));
    await waitFor(async () => {
      const { ranges, axes } = await client.linePlots.retrieve(key);
      expect(differences(lineplot.linePlotZ, { ranges, axes })).toEqual(["ranges"]);
    });
  });
});
