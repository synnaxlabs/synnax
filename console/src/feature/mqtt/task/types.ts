// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type icd, mqtt, rack, type task } from "@synnaxlabs/client";
import { zod } from "@synnaxlabs/x";
import * as z from "zod";

import type { Broker } from "@/feature/mqtt/broker";
import { Task } from "@/platform/task";

export const PREFIX = rack.integrationZ.enum.mqtt;

export type QoS = mqtt.QoS;

const SPARKPLUG_ID_PATTERN = /^[^/+#]*$/;

/**
 * @param label - The name of the ID in the issue message.
 * @returns a schema for an ID that can be one level of a Sparkplug B topic.
 */
const sparkplugIDZ = (label: string) =>
  z.string().regex(SPARKPLUG_ID_PATTERN, `${label} must not hold /, +, or #`);

export type SparkplugDataType = mqtt.SparkplugDataType;

/** The identity of a Sparkplug B tag. An empty device names a tag of the edge node. */
export interface SparkplugTagID extends Pick<
  mqtt.SparkplugReadEntry,
  "group" | "edgeNode" | "device" | "tag"
> {}

/** @returns the key of a Sparkplug B edge node. */
export const nodeKey = ({
  group,
  edgeNode,
}: Pick<SparkplugTagID, "group" | "edgeNode">): string => `${group}/${edgeNode}`;

/**
 * @returns the key of a Sparkplug B tag. The device level is always present, because a
 * tag name can hold a slash.
 */
export const tagKey = (id: SparkplugTagID): string =>
  `${nodeKey(id)}/${id.device}/${id.tag}`;

/** What a browse dialog reads from a message of a topic that a task holds. */
export interface HeldMessage {
  key: icd.MessageKey;
  name: string;
  match?: icd.JSONMatch;
  fields: { pointer: string }[];
}

/** What a browse dialog reads from an item that a task holds. */
export type HeldEntry =
  | { type: "plain"; topic: string; icd: icd.Key; messages: HeldMessage[] }
  | ({ type: "sparkplug" } & SparkplugTagID);

const deployTopicZ = z
  .string()
  .min(1, "Topic is required")
  .regex(/^[^+#]*$/, "Topic must not hold the wildcards + or #");

// The Core skips disabled items, so only the enabled ones must be complete.
const validateEnabled =
  (strict: z.ZodType) => (ctx: z.core.ParsePayload<{ disabled: boolean }[]>) => {
    for (const [i, item] of ctx.value.entries()) {
      if (item.disabled) continue;
      const result = strict.safeParse(item);
      if (result.success) continue;
      for (const { message, path } of result.error.issues)
        ctx.issues.push({
          continue: true,
          code: "custom",
          input: item,
          message,
          path: [i, ...path],
        });
    }
  };

export const READ_TYPE = `${PREFIX}_read`;

export interface PlainReadEntry extends mqtt.PlainReadEntry {}

export interface SparkplugReadEntry extends mqtt.SparkplugReadEntry {}

export type ReadEntry = PlainReadEntry | SparkplugReadEntry;

const DEPLOY_SPARKPLUG_TAG_SHAPE = {
  group: sparkplugIDZ("Group").min(1, "Group is required"),
  edgeNode: sparkplugIDZ("Edge node").min(1, "Edge node is required"),
  device: sparkplugIDZ("Device"),
  tag: z.string().min(1, "Tag is required"),
};

const deployReadEntryZ = z.discriminatedUnion("type", [
  mqtt.plainReadEntryZ.extend({ topic: deployTopicZ }),
  mqtt.sparkplugReadEntryZ.extend(DEPLOY_SPARKPLUG_TAG_SHAPE),
]);

type Item =
  | Pick<PlainReadEntry, "type" | "disabled" | "topic">
  | Pick<SparkplugReadEntry, "type" | "disabled" | keyof SparkplugTagID>;

// The Core skips disabled items, so they may share a topic or a tag with an enabled
// one.
const validateItems = (label: string) => (ctx: z.core.ParsePayload<Item[]>) => {
  if (ctx.value.every(({ disabled }) => disabled))
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: `At least one ${label} must be enabled`,
      path: [],
    });
  const seen = { plain: new Set<string>(), sparkplug: new Set<string>() };
  for (const [i, item] of ctx.value.entries()) {
    if (item.disabled) continue;
    const [field, name, key] =
      item.type === "plain"
        ? ["topic", item.topic, item.topic]
        : ["tag", item.tag, tagKey(item)];
    if (name === "") continue;
    if (seen[item.type].has(key))
      ctx.issues.push({
        continue: true,
        code: "custom",
        input: ctx.value,
        message: `Duplicate ${field} "${name}"`,
        path: [i, field],
      });
    else seen[item.type].add(key);
  }
};

export const deployReadConfigZ = mqtt.readConfigZ.extend({
  device: Task.deviceKeyZ,
  entries: mqtt.readEntryZ
    .array()
    .check(validateEnabled(deployReadEntryZ), validateItems("entry")),
});

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: mqtt.readConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;

export const WRITE_TYPE = `${PREFIX}_write`;

export interface PlainWriteTarget extends mqtt.PlainWriteTarget {}

export interface SparkplugWriteTarget extends mqtt.SparkplugWriteTarget {}

export type WriteTarget = PlainWriteTarget | SparkplugWriteTarget;

const deployWriteTargetZ = z.discriminatedUnion("type", [
  mqtt.plainWriteTargetZ.extend({ topic: deployTopicZ }),
  mqtt.sparkplugWriteTargetZ.extend(DEPLOY_SPARKPLUG_TAG_SHAPE),
]);

export const deployWriteConfigZ = mqtt.writeConfigZ.extend({
  device: Task.deviceKeyZ,
  targets: mqtt.writeTargetZ
    .array()
    .check(validateEnabled(deployWriteTargetZ), validateItems("target")),
});

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: mqtt.writeConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type WriteSchemas = typeof WRITE_SCHEMAS;

export const EDGE_TYPE = `${PREFIX}_sparkplug_edge`;

export interface EdgeTag extends mqtt.EdgeTag {}

// Every birth of an edge node declares these tags.
const RESERVED_TAG_NAMES = new Set(["bdSeq", "Node Control/Rebirth"]);

const deployEdgeTagZ = mqtt.edgeTagZ.extend({
  name: z
    .string()
    .min(1, "Name is required")
    .refine((name) => !RESERVED_TAG_NAMES.has(name), "Sparkplug B reserves the name"),
  channel: channel.keyZ.refine((key) => key !== 0, "A channel is required"),
});

const validateAnyTagEnabled = (ctx: z.core.ParsePayload<EdgeTag[]>) => {
  if (ctx.value.every(({ disabled }) => disabled))
    ctx.issues.push({
      continue: true,
      code: "custom",
      input: ctx.value,
      message: "At least one tag must be enabled",
      path: [],
    });
};

// Two enabled tags may publish one channel under two names, so only the name is
// checked for duplicates.
const validateTagNames = zod.uniqueBy<EdgeTag, "name">(
  "name",
  (name) => `Duplicate name "${name}"`,
  ({ disabled, name }) => disabled || name === "",
);

export const deployEdgeConfigZ = mqtt.edgeConfigZ.extend({
  device: Task.deviceKeyZ,
  group: sparkplugIDZ("Group").min(1, "Group is required"),
  edgeNode: sparkplugIDZ("Edge node").min(1, "Edge node is required"),
  tags: mqtt.edgeTagZ
    .array()
    .check(validateEnabled(deployEdgeTagZ), validateAnyTagEnabled, validateTagNames),
});

export const EDGE_SCHEMAS = {
  type: z.literal(EDGE_TYPE),
  config: mqtt.edgeConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type EdgeSchemas = typeof EDGE_SCHEMAS;

/** A Sparkplug B tag and the data type the broker reports for it. */
export interface SparkplugTag
  extends SparkplugTagID, Pick<Broker.BrowsedSparkplugTag, "dataType"> {}
