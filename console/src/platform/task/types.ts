// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, task } from "@synnaxlabs/client";
import type { Task } from "@synnaxlabs/pluto";
import { deep, errors } from "@synnaxlabs/x";
import * as z from "zod";

/** The values of a form over a task with the schemas S. */
export type Values<S extends task.Schemas = task.Schemas> = z.infer<Task.FormSchema<S>>;

/** The path to the values of any task form. */
export const formPath = deep.path<Values>();

export type Command = "start" | "stop";

/** The status data of a task whose config the Driver rejected, one error per field. */
export const fieldErrorsZ = z.object({
  errors: z.array(z.object({ path: z.string(), message: z.string() })),
});

/**
 * A deploy refusal of one config field. The task form shows its message on the field at
 * path, a camelCase path under the config, such as `channels.0.nodeID`.
 */
export class ConfigFieldError extends errors.createTyped("console.task.config_field") {
  readonly path: string;

  constructor(path: string, message: string) {
    super(message);
    this.path = path;
  }
}

// Deploy-time only: shape schemas keep device lax so drafts round-trip.
export const deviceKeyZ = z
  .string({ error: "Device is required" })
  .min(1, "Device is required");

// The channel shape every generated task config carries.
export interface Channel {
  disabled: boolean;
  key: string;
}

const enabledFirst = <C extends Channel>(channels: C[]): C[] =>
  channels.toSorted((a, b) => Number(a.disabled) - Number(b.disabled));

/**
 * @returns the first channel on each port, an enabled one if any. Channels on one port
 * share its data channel, and deploying the task creates it from this one.
 */
export const firstPerPort = <C extends Channel>(
  channels: C[],
  portOf: (channel: C) => string,
): C[] => {
  const seen = new Set<string>();
  return enabledFirst(channels).filter((c) => {
    const port = portOf(c);
    if (seen.has(port)) return false;
    seen.add(port);
    return true;
  });
};

export const validateChannels = ({
  value: channels,
  issues,
}: z.core.ParsePayload<{ key: string }[]>) => {
  const keyToIndexMap = new Map<string, number>();
  channels.forEach(({ key }, i) => {
    if (!keyToIndexMap.has(key)) {
      keyToIndexMap.set(key, i);
      return;
    }
    const index = keyToIndexMap.get(key) as number;
    const code = "custom";
    const message = `Key ${key} is used for multiple channels`;
    issues.push({
      continue: true,
      code,
      message,
      path: [index, "key"],
      input: channels,
    });
    issues.push({ continue: true, code, message, path: [i, "key"], input: channels });
  });
};

/**
 * @returns the channel that an added channel copies: the channel with the given key, or
 * else the last channel. Returns undefined when there are no channels.
 */
export const channelToCopy = <C extends Channel>(
  channels: C[],
  copy?: string,
): C | undefined => channels.find(({ key }) => key === copy) ?? channels.at(-1);

// Spread over a duplicated channel to reset its Synnax channel bindings. unbindRead
// resets those of a read channel.
export const WRITE_CHANNEL_OVERRIDE = {
  cmdChannel: 0,
  stateChannel: 0,
  cmdChannelName: "",
  stateChannelName: "",
} as const;

export const validateChannelDevices = ({
  value: channels,
  issues,
}: z.core.ParsePayload<{ device?: string }[]>) => {
  channels.forEach(({ device }, i) => {
    if (device != null && device !== "") return;
    issues.push({
      continue: true,
      code: "custom",
      message: "Device is required",
      path: [i, "device"],
      input: channels,
    });
  });
};

export const validateEnabledChannel = ({
  value: channels,
  issues,
}: z.core.ParsePayload<Channel[]>) => {
  if (channels.some(({ disabled }) => !disabled)) return;
  issues.push({
    continue: true,
    code: "custom",
    message: "At least one enabled channel is required",
    input: channels,
  });
};

/** Says which channels of a task, at the two indexes, share a Synnax channel. */
const sharedChannelMessage = <C>(
  channels: C[],
  nameOf: (channel: C) => string,
  first: number,
  second: number,
): string => {
  const [a, b] = [nameOf(channels[first]), nameOf(channels[second])];
  if (first === second)
    return `${a} uses one channel for its command and its state. Give each its own channel, then deploy the task.`;
  const subject = a === b ? `Two entries for ${a}` : `${a} and ${b} both`;
  return `${subject} use one channel. Give each its own channel, or switch one off, then deploy the task.`;
};

interface ReadChannelValue extends Channel {
  channel: channel.Key;
  name: string;
}

/**
 * Checks that no two channels of a read task share a key, a name, or a Synnax channel.
 * @param nameOf - names a channel as its form does, by its port, node, or tag.
 */
export const validateReadChannels =
  <C extends ReadChannelValue>(nameOf: (channel: NoInfer<C>) => string) =>
  (ctx: z.core.ParsePayload<C[]>) => {
    validateChannels(ctx);
    const { value: channels, issues } = ctx;
    const channelToIndexMap = new Map<channel.Key, number>();
    const nameToIndexMap = new Map<string, number>();
    channels.forEach(({ channel, name, disabled }, i) => {
      if (name !== "" && !nameToIndexMap.has(name)) nameToIndexMap.set(name, i);
      else if (name !== "") {
        const index = nameToIndexMap.get(name) as number;
        const code = "custom";
        const message = `Name ${name} is used for multiple channels`;
        issues.push({
          continue: true,
          code,
          message,
          path: [index, "name"],
          input: channels,
        });
        issues.push({
          continue: true,
          code,
          message,
          path: [i, "name"],
          input: channels,
        });
      }
      // The Driver skips a disabled channel, so it can share a Synnax channel.
      if (channel === 0 || disabled) return;
      if (!channelToIndexMap.has(channel)) {
        channelToIndexMap.set(channel, i);
        return;
      }
      const index = channelToIndexMap.get(channel) as number;
      const code = "custom";
      const message = sharedChannelMessage(channels, nameOf, index, i);
      issues.push({
        continue: true,
        code,
        message,
        path: [index, "channel"],
        input: channels,
      });
      issues.push({
        continue: true,
        code,
        message,
        path: [i, "channel"],
        input: channels,
      });
    });
  };

export type WriteChannelType = "cmd" | "state";

interface IndexAndType {
  index: number;
  type: WriteChannelType;
}

const WRITE_CHANNEL_TYPES: WriteChannelType[] = ["cmd", "state"];

// A channel type with no Synnax channels has none of the channel fields.
interface WriteChannelValue extends Channel {
  cmdChannel?: channel.Key;
  stateChannel?: channel.Key;
  cmdChannelName?: string;
  stateChannelName?: string;
}

/**
 * Checks that no two channels of a write task share a key, a name, or a Synnax channel.
 * @param nameOf - names a channel as its form does, by its port or node.
 */
export const validateWriteChannels =
  <C extends WriteChannelValue>(nameOf: (channel: NoInfer<C>) => string) =>
  (ctx: z.core.ParsePayload<C[]>) => {
    validateChannels(ctx);
    const { value: channels, issues } = ctx;
    const channelsToIndexMap = new Map<channel.Key, IndexAndType>();
    const nameToIndexMap = new Map<string, IndexAndType>();
    const pushPair = (
      first: IndexAndType,
      i: number,
      type: WriteChannelType,
      message: string,
      field: (type: WriteChannelType) => string,
    ) => {
      issues.push({
        continue: true,
        code: "custom",
        message,
        path: [first.index, field(first.type)],
        input: channels,
      });
      issues.push({
        continue: true,
        code: "custom",
        message,
        path: [i, field(type)],
        input: channels,
      });
    };
    const nameField = (type: WriteChannelType) => `${type}ChannelName`;
    const keyField = (type: WriteChannelType) => `${type}Channel`;
    channels.forEach((ch, i) => {
      const names: Record<WriteChannelType, string> = {
        cmd: ch.cmdChannelName ?? "",
        state: ch.stateChannelName ?? "",
      };
      const keys: Record<WriteChannelType, channel.Key> = {
        cmd: ch.cmdChannel ?? 0,
        state: ch.stateChannel ?? 0,
      };
      for (const type of WRITE_CHANNEL_TYPES) {
        const name = names[type];
        const first = nameToIndexMap.get(name);
        if (name !== "" && first == null) nameToIndexMap.set(name, { index: i, type });
        else if (first != null)
          pushPair(
            first,
            i,
            type,
            `Name ${name} is used for multiple channels`,
            nameField,
          );
        // The Driver skips a disabled channel, so it can share a Synnax channel.
        const key = keys[type];
        if (key === 0 || ch.disabled) continue;
        const firstKey = channelsToIndexMap.get(key);
        if (firstKey == null) channelsToIndexMap.set(key, { index: i, type });
        else
          pushPair(
            firstKey,
            i,
            type,
            sharedChannelMessage(channels, nameOf, firstKey.index, i),
            keyField,
          );
      }
    });
  };

interface ConfigWithSampleRateAndStreamRate {
  sampleRate: number;
  streamRate: number;
}
export const validateStreamRate = (
  ctx: z.core.ParsePayload<ConfigWithSampleRateAndStreamRate>,
) => {
  const {
    value: { sampleRate, streamRate },
    issues,
  } = ctx;
  if (sampleRate < streamRate)
    issues.push({
      continue: true,
      code: "custom",
      message: "Stream rate must be less than or equal to the sample rate",
      path: ["streamRate"],
      input: { sampleRate, streamRate },
    });
};
