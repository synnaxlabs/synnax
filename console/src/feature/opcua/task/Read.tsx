// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/task/Task.css";

import { channel, opcua } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { DataType, deep, primitive } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { Device } from "@/feature/opcua/device";
import {
  type ChannelGetter,
  type ChannelNamer,
  createForm,
  type ExtraItemProps,
} from "@/feature/opcua/task/Form";
import {
  deployReadConfigZ,
  READ_RATES,
  READ_SCHEMAS,
  type ReadChannel,
  type ReadSchemas,
} from "@/feature/opcua/task/types";
import { CSS } from "@/platform/css";
import { Scale } from "@/platform/scale";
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
  const ctx = Form.useContext();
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
  const ctx = Form.useContext();
  const dataType = Form.useFieldValue(path.dataType, { optional: true });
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
  const time = Form.useFieldValue(timePath, { optional: true });
  const state = Form.useFieldState(timePath, { optional: true });
  Form.useStatusDisplay(state == null ? null : timePath);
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

const DEFAULT_STREAM_RATE = opcua.readConfigZ.parse({}).streamRate;

const Properties = (): ReactElement => {
  const samplingType = Form.useFieldValue(path.config.sampling.type);
  return (
    <>
      <Device.Select />
      <Flex.Box x wrap>
        <Form.Field<opcua.Sampling>
          label="Sampling mode"
          path={path.config.sampling}
          onChange={({ type }, { get, set }) => {
            if (type !== "unary") return;
            const { value: sampleRate } = get(path.config.sampleRate);
            set(path.config.streamRate, Math.min(DEFAULT_STREAM_RATE, sampleRate));
          }}
        >
          {({ value, onChange }) => (
            <Select.Buttons<opcua.SamplingType>
              value={value.type}
              onChange={(type: opcua.SamplingType) =>
                onChange(type === "array" ? { type, size: 1 } : { type })
              }
            >
              <Select.Item itemKey="unary">Scalar</Select.Item>
              <Select.Item itemKey="array">Array</Select.Item>
            </Select.Buttons>
          )}
        </Form.Field>
        <TimeField />
        <Task.Fields.SampleRate />
        {samplingType === "array" ? (
          <Form.NumericField
            label="Array size"
            path={deep.variant(path.config.sampling, "type", "array").size}
            className={CSS.B("opc-array-size-field")}
          />
        ) : (
          <Task.Fields.StreamRate />
        )}
        <Task.Fields.NaNFill />
        <Task.FolderField />
      </Flex.Box>
    </>
  );
};

const getChannel: ChannelGetter<ReadChannel> = (entry, key) => ({
  path: entry.channel,
  label: "Channel",
  id: Task.getChannelNameID(key),
});

const channelName: ChannelNamer = ({ name, nodeName }) => {
  if (primitive.isNonZero(name)) return name;
  return nodeName === "" ? undefined : channel.escapeInvalidName(nodeName);
};

const TaskForm: FC = createForm<ReadChannel>({
  path: path.config.channels,
  convertNodeToChannel,
  getChannel,
  channelName,
  contextMenuItems: Task.readChannelContextMenuItem,
  getScaling: ({ scale, raw }) => ({ path: scale, rawPath: raw }),
  children: timeItem,
  timed: true,
  tareable: true,
});

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(Form.useFieldValue(path.config.channels)));

export const Read = Task.wrapForm({
  type: "opc_read",
  Properties,
  Form: TaskForm,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  saveRule: READ_RATES,
  useRedeployTooltip,
});
