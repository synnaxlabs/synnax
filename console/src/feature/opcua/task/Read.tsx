// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/task/Task.css";

import { channel, NotFoundError, type opcua, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Select as PSelect } from "@synnaxlabs/lyra/select";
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
  type ReadConfig,
  type ReadSchemas,
} from "@/feature/opcua/task/types";
import { CSS } from "@/platform/css";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const IsIndexItem = ({ path }: ExtraItemProps<ReadChannel>): ReactElement => {
  const dataType = PForm.useFieldValue(path.dataType, { optional: true });
  return (
    <PForm.CheckboxField
      path={path.isIndex}
      label="Use as index"
      x
      align="center"
      showHelpText={false}
      visible={DataType.TIMESTAMP.equals(dataType ?? "")}
    />
  );
};

const isIndexItem = Component.renderProp(IsIndexItem);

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

const convertNodeToChannel = (node: Device.ScannedNode): ReadChannel => ({
  key: node.field === "" ? node.nodeId : Device.nodeIdentity(node),
  nodeName: node.name,
  nodeId: node.nodeId,
  field: node.field,
  channel: 0,
  disabled: false,
  isIndex: false,
  dataType: node.dataType,
  name: "",
});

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
  children: isIndexItem,
  resolve,
  indexed: true,
  tareable: true,
});

interface IndexChannel {
  key: channel.Key;
  /** True when the index channel is new. */
  created: boolean;
}

const channelName = ({ name, nodeName }: ReadChannel): string =>
  primitive.isNonZero(name) ? name : channel.escapeInvalidName(nodeName, true);

interface DetermineIndexChannelParams {
  client: Synnax;
  config: ReadConfig;
  target: Device.Target;
  taskName: string;
}

const determineIndexChannel = async ({
  client,
  config,
  target,
  taskName,
}: DetermineIndexChannelParams): Promise<IndexChannel> => {
  const indexChannelInTaskConfig = config.channels.find(({ isIndex }) => isIndex);
  if (indexChannelInTaskConfig) {
    const existingIndex = Device.readChannel(target.bindings, indexChannelInTaskConfig);
    if (existingIndex)
      try {
        const { isIndex, key, name } = await client.channels.retrieve(existingIndex);
        if (!isIndex)
          throw new Error(
            `${indexChannelInTaskConfig.nodeName} already exists as ${name}, which is not an index channel. Disable "use as index" on ${indexChannelInTaskConfig.nodeName} and reconfigure.`,
          );
        if (!target.bindings.indexes.includes(key)) target.bindings.indexes.push(key);
        Device.bindRead(target.bindings, indexChannelInTaskConfig, key);
        return { key, created: false };
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
      }
    const { key } = await client.channels.create({
      name: channelName(indexChannelInTaskConfig),
      dataType: "timestamp",
      isIndex: true,
    });
    target.bindings.indexes.push(key);
    Device.bindRead(target.bindings, indexChannelInTaskConfig, key);
    return { key, created: true };
  }

  // A channel that already exists gives its index.
  for (const ch of config.channels) {
    const existingChannelKey = Device.readChannel(target.bindings, ch);
    if (existingChannelKey)
      try {
        const { index } = await client.channels.retrieve(existingChannelKey);
        if (!target.bindings.indexes.includes(index))
          target.bindings.indexes.push(index);
        return { key: index, created: false };
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
      }
  }

  const idxCh = await client.channels.create({
    name: `${channel.escapeInvalidName(target.name)}_time_for_${channel.escapeInvalidName(taskName)}`,
    dataType: "timestamp",
    isIndex: true,
  });
  target.bindings.indexes.push(idxCh.key);
  return { key: idxCh.key, created: true };
};

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (
  client,
  config,
  name,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const target = await Device.retrieveTarget(client, config.device);
  const before = deep.copy(target.bindings);

  const { key: index, created } = await determineIndexChannel({
    client,
    target,
    config,
    taskName: name,
  });

  const createdKeys: channel.Key[] = created ? [index] : [];
  try {
    const toCreate: ReadChannel[] = [];
    for (const ch of config.channels) {
      const exKey = Device.readChannel(target.bindings, ch);
      if (!exKey) {
        toCreate.push(ch);
        continue;
      }
      try {
        const rCh = await client.channels.retrieve(exKey);
        if (rCh.index !== index)
          throw new Error(
            `Channel ${ch.nodeName} already exists as ${rCh.name}. Move all channels from ${name} to the task that reads ${rCh.name}.`,
          );
      } catch (e) {
        if (NotFoundError.matches(e)) toCreate.push(ch);
        else throw errors.fromUnknown(e);
      }
    }
    if (toCreate.length > 0) {
      const channels = await client.channels.create(
        toCreate.map((ch) => ({ dataType: ch.dataType, name: channelName(ch), index })),
      );
      createdKeys.push(...channels.map(({ key }) => key));
      channels.forEach(({ key }, i) =>
        Device.bindRead(target.bindings, toCreate[i], key),
      );
    }
    config.channels = config.channels.map((c) => ({
      ...c,
      channel: Device.readChannel(target.bindings, c),
    }));
    await Device.writeBindings(client, target.key, before, target.bindings);
  } catch (e) {
    // Left in place, the new channels would take their names from a retry.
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
