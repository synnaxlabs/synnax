// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/task/Task.css";

import { channel, type opcua, PathError, type Synnax } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select as PSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { DataType, deep, errors, primitive } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { Device } from "@/feature/opcua/device";
import {
  type ChannelKeyAndIDGetter,
  createForm,
  type ExtraItemProps,
} from "@/feature/opcua/task/Form";
import {
  deployReadConfigZ,
  READ_SCHEMAS,
  type ReadChannel,
  type ReadSchemas,
} from "@/feature/opcua/task/types";
import { CSS } from "@/platform/css";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const timePath = path.config.time;

const toTimeNode = ({ nodeId, nodeName, field }: ReadChannel): opcua.TimeNode => ({
  nodeId,
  nodeName,
  field,
});

const convertNodeToChannel = (node: Device.ScannedNode): ReadChannel => ({
  key: node.field === "" ? node.nodeId : Device.nodeIdentity(node),
  nodeName: node.name,
  nodeId: node.nodeId,
  field: node.field,
  channel: 0,
  disabled: false,
  dataType: node.dataType,
  name: "",
});

const toChannel = ({ nodeId, nodeName, field }: opcua.TimeNode): ReadChannel =>
  convertNodeToChannel({
    key: "",
    name: nodeName,
    nodeId,
    field,
    dataType: DataType.TIMESTAMP.toString(),
    isArray: false,
    nodeClass: "Variable",
  });

/**
 * @returns a function that makes the entry the time of the task, or with null, puts
 * the time node back in the channel list. The old time node goes back in the list in
 * place of the entry, unless the list already reads it.
 */
const useSetTime = (): ((entry: ReadChannel | null) => void) => {
  const ctx = PForm.useContext();
  return (entry) => {
    const channels = ctx.get(path.config.channels).value;
    const time = ctx.get(timePath, { optional: true })?.value;
    const at = entry == null ? -1 : channels.findIndex(({ key }) => key === entry.key);
    const next = channels.filter((_, i) => i !== at);
    if (time != null) {
      const back = toChannel(time);
      const identity = Device.nodeIdentity(back);
      if (!next.some((c) => Device.nodeIdentity(c) === identity))
        next.splice(at === -1 ? next.length : at, 0, back);
    }
    ctx.batch(() => {
      ctx.set(path.config.channels, next);
      if (entry == null) ctx.remove(timePath);
      else ctx.set(timePath, toTimeNode(entry));
    });
  };
};

const USE_AS_TIME_TOOLTIP = "Time every channel of the task by the value of this node";

const UseAsTimeItem = ({ path }: ExtraItemProps<ReadChannel>): ReactElement | null => {
  const ctx = PForm.useContext();
  const dataType = PForm.useFieldValue(path.dataType, { optional: true });
  const isPreview = Task.useIsPreview();
  const setTime = useSetTime();
  if (isPreview || !DataType.TIMESTAMP.equals(dataType ?? "")) return null;
  return (
    <Button.Button
      variant="outlined"
      size="small"
      tooltip={USE_AS_TIME_TOOLTIP}
      onClick={() => setTime(ctx.get(path).value)}
    >
      Use as time
    </Button.Button>
  );
};

const timeItem = Component.renderProp(UseAsTimeItem);

const DRIVER_CLOCK = "Driver clock";

const MOVE_TO_CHANNELS = "Move to channels";

/** The node that gives the time of the task, or the Driver clock when it has none. */
const TimeField = (): ReactElement => {
  const time = PForm.useFieldValue(timePath, { optional: true });
  const state = PForm.useFieldState(timePath, { optional: true });
  PForm.useStatusDisplay(state == null ? null : timePath);
  const isPreview = Task.useIsPreview();
  const setTime = useSetTime();
  const status = state?.status;
  return (
    <Input.Item
      label="Time"
      padHelpText
      helpText={status?.message}
      status={status?.variant}
      className={CSS.B("opc-time-field")}
    >
      <Flex.Box
        x
        align="center"
        gap="small"
        className={CSS.BE("opc-time-field", "value")}
      >
        {time == null ? (
          <Text.Text level="p" color={8}>
            {DRIVER_CLOCK}
          </Text.Text>
        ) : (
          <Text.Text level="p" color={10} overflow="fade" title={time.nodeId}>
            {primitive.isNonZero(time.nodeName) ? time.nodeName : time.nodeId}
          </Text.Text>
        )}
        {time != null && !isPreview && (
          <Button.Button
            variant="text"
            size="small"
            tooltip={MOVE_TO_CHANNELS}
            aria-label={MOVE_TO_CHANNELS}
            onClick={() => setTime(null)}
          >
            <Icon.Close />
          </Button.Button>
        )}
      </Flex.Box>
    </Input.Item>
  );
};

const Properties = (): ReactElement => {
  const samplingType = PForm.useFieldValue(path.config.sampling.type);
  return (
    <>
      <Device.Select />
      <Flex.Box x wrap>
        <PForm.Field<opcua.Sampling>
          label="Sampling mode"
          path={path.config.sampling}
          onChange={({ type }, { set }) => {
            if (type === "unary") set(path.config.streamRate, 25);
          }}
        >
          {({ value, onChange }) => (
            <PSelect.Buttons<opcua.SamplingType>
              value={value.type}
              onChange={(type: opcua.SamplingType) =>
                onChange(type === "array" ? { type, size: 1 } : { type })
              }
            >
              <PSelect.Item itemKey="unary">Scalar</PSelect.Item>
              <PSelect.Item itemKey="array">Array</PSelect.Item>
            </PSelect.Buttons>
          )}
        </PForm.Field>
        <TimeField />
        <Task.Fields.SampleRate />
        {samplingType === "array" ? (
          <PForm.NumericField
            label="Array size"
            path={deep.variant(path.config.sampling, "type", "array").size}
            className={CSS.B("opc-array-size-field")}
          />
        ) : (
          <Task.Fields.StreamRate />
        )}
        <Task.Fields.NaNFill />
      </Flex.Box>
    </>
  );
};

const getChannelKeyAndID: ChannelKeyAndIDGetter<ReadChannel> = ({ channel, key }) => ({
  key: channel,
  id: Task.getChannelNameID(key),
});

const resolve = (bindings: Device.Bindings, ch: ReadChannel) => ({
  channel: Device.readChannel(bindings, ch),
});

const TaskForm: FC = createForm<ReadChannel>({
  path: path.config.channels,
  convertNodeToChannel,
  getChannelKeyAndID,
  contextMenuItems: Task.readChannelContextMenuItem,
  children: timeItem,
  resolve,
  timed: true,
  tareable: true,
});

const channelName = ({ name, nodeName }: ReadChannel): string =>
  primitive.isNonZero(name) ? name : channel.escapeInvalidName(nodeName, true);

interface ReadPlan {
  /** The index of the new channels, or 0 when deploying creates one. */
  index: channel.Key;
  /** The channel that each enabled entry keeps, by key. */
  keeps: Map<string, channel.Key>;
  /** The name of the channel that deploying creates for each other entry, by key. */
  creates: Map<string, string>;
  /** An entry that keeps a channel of another index, with that channel. */
  conflict?: { entry: ReadChannel; channel: channel.Channel };
}

// An entry whose own channel is an index channel times its index with the value of its
// node, as a v0.62 task did. It keeps that channel with no binding, and never gives its
// index to a new channel, which would then take the time of the node. Every other
// entry keeps the channel that the server binds to its node. New channels take the
// index of the first data channel of the task, else of the first data channel that the
// server binds and the caller can retrieve, so two tasks with one name do not share an
// index by its name. A channel that the caller cannot retrieve is one of another task,
// so it counts as gone.
const planReads = (
  planner: Task.Planner,
  { bindings }: Device.Target,
  channels: ReadChannel[],
): ReadPlan => {
  const enabled = channels.filter(({ disabled }) => !disabled);
  const own = new Map(enabled.map((c) => [c.key, planner.retrieve(c.channel)]));
  const bound = new Map(
    enabled.map((c) => {
      const key = Device.readChannel(bindings, c);
      const isOwn = primitive.isNonZero(key) && key === c.channel;
      return [c.key, isOwn ? planner.retrieve(key) : planner.retrieveVisible(key)];
    }),
  );
  const mapped = bindings.reads.map(({ channel }) => planner.retrieveVisible(channel));
  planner.readNames(
    enabled.filter(({ name }) => !primitive.isNonZero(name)).map(channelName),
  );
  const timesItself = (c: ReadChannel): boolean => own.get(c.key)?.isIndex === true;
  const data = enabled.filter((c) => !timesItself(c));
  const indexed = (ch: channel.Channel | null | undefined): ch is channel.Channel =>
    ch != null && !ch.isIndex && primitive.isNonZero(ch.index);
  const mine = data
    .map((c) => {
      const ch = bound.get(c.key);
      return ch?.key === c.channel ? ch : null;
    })
    .find(indexed);
  const other = [...data.map((c) => bound.get(c.key)), ...mapped].find(indexed);
  const index =
    mine != null
      ? (planner.retrieve(mine.index)?.key ?? 0)
      : (planner.retrieveVisible(other?.index ?? 0)?.key ?? 0);
  const plan: ReadPlan = { index, keeps: new Map(), creates: new Map() };
  for (const c of enabled) {
    if (timesItself(c)) {
      plan.keeps.set(c.key, c.channel);
      continue;
    }
    const ch = bound.get(c.key);
    if (ch == null) {
      const name = primitive.isNonZero(c.name) ? c.name : planner.claim(channelName(c));
      plan.creates.set(c.key, name);
      continue;
    }
    plan.keeps.set(c.key, ch.key);
    // A virtual channel has no index.
    if (plan.conflict == null && !ch.virtual && ch.index !== index)
      plan.conflict = { entry: c, channel: ch };
  }
  return plan;
};

// A channel that holds the name could be the index of another task, so the task does
// not take it.
const createIndex = async (
  client: Synnax,
  target: Device.Target,
  taskName: string,
): Promise<channel.Key> => {
  const name = `${channel.escapeInvalidName(target.name)}_time_for_${channel.escapeInvalidName(taskName)}`;
  try {
    const created = await client.channels.create({
      name,
      dataType: "timestamp",
      isIndex: true,
    });
    return created.key;
  } catch (e) {
    if (!PathError.matches(e)) throw errors.fromUnknown(e);
    const taken = await client.channels.retrieve({ name: [name] });
    if (taken.length === 0) throw errors.fromUnknown(e);
    throw new Error(
      `A channel named ${name} already exists. Rename or delete it, or give the ` +
        "task a channel that it indexes, then deploy again.",
      { cause: e },
    );
  }
};

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (
  client,
  config,
  name,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const target = await Device.retrieveTarget(client, config.device);
  const before = deep.copy(target.bindings);
  const plan = await Task.planChannels(client, (planner) =>
    planReads(planner, target, config.channels),
  );
  if (plan.conflict != null) {
    const { entry, channel: ch } = plan.conflict;
    throw new Error(
      `Channel ${entry.nodeName} already exists as ${ch.name}. Move all channels from ${name} to the task that reads ${ch.name}.`,
    );
  }
  const toCreate = config.channels.filter(
    (c) => !c.disabled && plan.creates.has(c.key),
  );
  let { index } = plan;
  const createdKeys: channel.Key[] = [];
  if (toCreate.length > 0 && index === 0) {
    index = await createIndex(client, target, name);
    createdKeys.push(index);
  }
  const keys = new Map(plan.keeps);
  try {
    if (toCreate.length > 0) {
      const channels = await client.channels.create(
        toCreate.map((c) => ({
          name: plan.creates.get(c.key) ?? channelName(c),
          dataType: c.dataType,
          index,
        })),
      );
      createdKeys.push(...channels.map(({ key }) => key));
      channels.forEach(({ key }, i) => {
        keys.set(toCreate[i].key, key);
        Device.bindRead(target.bindings, toCreate[i], key);
      });
    }
    config.channels = config.channels.map((c) =>
      c.disabled ? c : { ...c, channel: keys.get(c.key) ?? 0 },
    );
    await Device.writeBindings(client, target.key, before, target.bindings);
  } catch (e) {
    // Left in place, the new channels would take their names from a retry. A found
    // index is never in createdKeys.
    if (createdKeys.length > 0)
      await client.channels.delete(createdKeys).catch(console.error);
    throw errors.fromUnknown(e);
  }
  return [config, target.rack];
};

export const Read = Task.wrapForm({
  type: "opc_read",
  Properties,
  Form: TaskForm,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  onConfigure,
});
