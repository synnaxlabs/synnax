// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type device, kafka } from "@synnaxlabs/client";
import { caseconv } from "@synnaxlabs/x";
import * as z from "zod";

import { Task } from "@/platform/task";

export const MAKE = "kafka";
export const INTEGRATION_KEY = "kafka";
const makeZ = z.literal(MAKE);
const modelZ = z.literal("cluster");

const propertiesZ = kafka.propertiesZ.extend({
  brokers: z
    .string()
    .min(1, "Broker address is required")
    .array()
    .min(1, "At least one broker is required"),
  read: Task.readPropertiesZ,
  /** The command channels of write targets, by topic, record key, and field. */
  write: caseconv.preserveCase(z.record(z.string(), channel.keyZ).default({})),
});

export interface Properties extends z.infer<typeof propertiesZ> {}

export type SASLType = kafka.SASLType;

export const ZERO_PROPERTIES: Properties = {
  brokers: [""],
  secure: false,
  caCertificate: "",
  sasl: { mechanism: "none" },
  read: {},
  write: {},
};

export interface Device extends device.Device<
  typeof propertiesZ,
  typeof makeZ,
  typeof modelZ
> {}

export const SCHEMAS = {
  properties: propertiesZ,
  make: makeZ,
  model: modelZ,
} as const satisfies device.DeviceSchemas<
  typeof propertiesZ,
  typeof makeZ,
  typeof modelZ
>;
