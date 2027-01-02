// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix, rack, task } from "@synnaxlabs/client";
import * as z from "zod";

import { Task } from "@/platform/task";

export const PREFIX = rack.integrationZ.enum.logix;

export type ReadChannel = logix.ReadChannel;

export type WriteChannel = logix.WriteChannel;

/** A channel of a read or a write task. */
export type Channel = ReadChannel | WriteChannel;

/** @returns a key that two names of one tag share. A controller ignores their case. */
export const tagKey = (tag: string): string => tag.toLowerCase();

const validateTags = ({ value: channels, issues }: z.core.ParsePayload<Channel[]>) => {
  for (const [i, { disabled, tag }] of channels.entries()) {
    if (disabled || tag !== "") continue;
    issues.push({
      continue: true,
      code: "custom",
      message: "Tag is required",
      path: [i, "tag"],
      input: channels,
    });
  }
};

const validateUniqueTags = ({
  value: channels,
  issues,
}: z.core.ParsePayload<WriteChannel[]>) => {
  const written = new Set<string>();
  for (const [i, { disabled, tag }] of channels.entries()) {
    if (disabled || tag === "") continue;
    const key = tagKey(tag);
    if (!written.has(key)) {
      written.add(key);
      continue;
    }
    issues.push({
      continue: true,
      code: "custom",
      message: "Another channel writes the same tag",
      path: [i, "tag"],
      input: channels,
    });
  }
};

export const READ_TYPE = `${PREFIX}_read`;

const readConfigZ = logix.readConfigZ;

export const deployReadConfigZ = logix.readConfigZ
  .safeExtend({
    device: Task.deviceKeyZ,
    channels: logix.readChannelZ
      .array()
      .check(Task.validateReadChannels(({ tag }) => tag))
      .check(Task.validateEnabledChannel)
      .check(validateTags),
    sampleRate: z.number().positive().max(10000),
    streamRate: z.number().positive().max(10000),
  })
  .check(task.validateReadConfigStreamRate);

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: readConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;

export const WRITE_TYPE = `${PREFIX}_write`;

const writeConfigZ = logix.writeConfigZ;

export const deployWriteConfigZ = logix.writeConfigZ.extend({
  device: Task.deviceKeyZ,
  channels: logix.writeChannelZ
    .array()
    .check(Task.validateChannels)
    .check(Task.validateEnabledChannel)
    .check(validateTags)
    .check(validateUniqueTags),
});

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: writeConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type WriteSchemas = typeof WRITE_SCHEMAS;
