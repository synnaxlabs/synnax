// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, rack, type task } from "@synnaxlabs/client";
import * as z from "zod";

import { Task } from "@/platform/task";

export const PREFIX = rack.integrationZ.enum.kafka;

// The topic pattern of a read that the Core stores on a cluster.
const READ_TOPIC =
  /^([a-zA-Z0-9_-][a-zA-Z0-9._-]{0,248}|[.][a-zA-Z0-9_-][a-zA-Z0-9._-]{0,247}|[.][.][a-zA-Z0-9._-]{1,247})$/;

const readTopicZ = z
  .string()
  .min(1, { error: "Topic is required", abort: true })
  .regex(
    READ_TOPIC,
    "Topic must be 1 to 249 letters, digits, '.', '_', or '-', and not '.' or '..'",
  );

export const READ_TYPE = `${PREFIX}_read`;

export interface ReadRecord extends kafka.ReadRecord {}

export interface ReadTopic extends kafka.ReadTopic {}

export type StartOffset = kafka.StartOffset;

// The Core skips disabled records, so they may share a key with an enabled one.
const validateRecords = (
  ctx: z.core.ParsePayload<Pick<ReadRecord, "disabled" | "recordKey">[]>,
) => {
  const seen = new Set<string>();
  for (const [i, { disabled, recordKey }] of ctx.value.entries()) {
    if (disabled) continue;
    if (!seen.has(recordKey)) {
      seen.add(recordKey);
      continue;
    }
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message:
        recordKey === ""
          ? "Only one record can read any key"
          : `Record key "${recordKey}" is used by another record`,
      path: [i, "recordKey"],
    });
  }
};

const validateTopics = (
  ctx: z.core.ParsePayload<Pick<ReadTopic, "name" | "records">[]>,
) => {
  if (ctx.value.every(({ records }) => records.every(({ disabled }) => disabled)))
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: "At least one record must be enabled",
      path: [],
    });
  const seen = new Set<string>();
  for (const [i, { name }] of ctx.value.entries()) {
    if (!seen.has(name)) {
      seen.add(name);
      continue;
    }
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: `Topic "${name}" is listed more than once`,
      path: [i, "name"],
    });
  }
};

export const deployReadConfigZ = kafka.readConfigZ.extend({
  device: Task.deviceKeyZ,
  topics: kafka.readTopicZ
    .extend({
      name: readTopicZ,
      records: kafka.readRecordZ.array().check(validateRecords),
    })
    .array()
    .check(validateTopics),
});

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: kafka.readConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;

export const WRITE_TYPE = `${PREFIX}_write`;

export interface WriteTarget extends kafka.WriteTarget {}

// The Core skips disabled targets, so only the enabled ones need a topic.
const validateTargets = (ctx: z.core.ParsePayload<WriteTarget[]>) => {
  if (ctx.value.every(({ disabled }) => disabled))
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: "At least one target must be enabled",
      path: [],
    });
  for (const [i, { disabled, topic }] of ctx.value.entries()) {
    if (disabled || topic !== "") continue;
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: "Topic is required",
      path: [i, "topic"],
    });
  }
};

export const deployWriteConfigZ = kafka.writeConfigZ.extend({
  device: Task.deviceKeyZ,
  targets: kafka.writeTargetZ.array().check(validateTargets),
});

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: kafka.writeConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type WriteSchemas = typeof WRITE_SCHEMAS;
