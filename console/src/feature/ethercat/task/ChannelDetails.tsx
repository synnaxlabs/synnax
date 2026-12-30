// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax, Telem } from "@synnaxlabs/pluto";
import { deep, primitive } from "@synnaxlabs/x";
import type { FC, ReactNode } from "react";
import type { z } from "zod";

import { Device } from "@/feature/ethercat/device";
import { useRetrieve } from "@/feature/ethercat/slave/queries";
import { ChannelSettings } from "@/feature/ethercat/task/ChannelSettings";
import { SelectEntryField } from "@/feature/ethercat/task/SelectEntryField";
import {
  type Channel,
  entryAt,
  type EntryChannel,
  getEntryLabel,
  getPortLabel,
  hasEntry,
  isCalibrated,
  type PDOType,
  READ_CHANNEL_SCHEMAS,
  type ReadChannel,
  readChannelName,
  type ReadSchemas,
  WRITE_CHANNEL_SCHEMAS,
  type WriteChannel,
  writeChannelNames,
} from "@/feature/ethercat/task/types";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const readPath = deep.path<Task.Values<ReadSchemas>>();

const SelectDataType = (props: Telem.SelectDataTypeProps) => (
  <Telem.SelectDataType {...props} hideVariableDensity />
);

const renderSelectDataType = Component.renderProp(SelectDataType);

export interface ChannelDetailsProps {
  path: deep.Path<Channel>;
  pdoType: PDOType;
  schema: z.ZodType<EntryChannel>;
  /** Fields shown after the data type while the channel has an entry. */
  entryFields?: ReactNode;
  /** Sections shown after the entry while the channel has one. */
  children?: ReactNode;
  /** Runs after the device of the channel changes. */
  onDeviceChange?: Device.SelectSlaveProps["onChange"];
}

const ChannelDetails: FC<ChannelDetailsProps> = ({
  path,
  pdoType,
  schema,
  entryFields,
  children,
  onDeviceChange,
}) => {
  const ch = Form.useFieldValue(path);
  const calibrated = hasEntry(ch) && "calibrated" in ch && ch.calibrated;
  return (
    <Form.Sections>
      <Form.Section title="Entry">
        <Device.SelectSlave path={path.device} onChange={onDeviceChange} />
        {ch.device != null && <Device.SetupNote slaveKey={ch.device} aligned />}
        <SelectEntryField path={path} pdoType={pdoType} schema={schema} />
        {hasEntry(ch) && !calibrated && (
          <Form.Field
            path={deep.variant(path, "type", "entry").dataType}
            label="Data type"
          >
            {renderSelectDataType}
          </Form.Field>
        )}
        {hasEntry(ch) && entryFields}
      </Form.Section>
      {hasEntry(ch) && children}
    </Form.Sections>
  );
};

/**
 * @returns what runs after the device of the read channel changes: it sets whether the
 * Driver calibrates the entry of the channel on the new slave.
 */
const useRecalibrate = (
  path: deep.Path<ReadChannel>,
): ((key: ethercat.slave.Key, ctx: Form.ContextValue) => void) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  return (key, { get, set }) => {
    if (client == null || primitive.isZero(key)) return;
    handleError(async () => {
      const slave = await client.ethercat.slaves.retrieve({ key });
      const ch = get<ReadChannel>(path).value;
      if (!hasEntry(ch) || ch.device !== key) return;
      set(deep.variant(path, "type", "entry").calibrated, isCalibrated(slave, ch));
    }, "Failed to retrieve device");
  };
};

/** The channel of the entry that the read channel at path has picked. */
const InputChannel = ({ path }: Pick<Task.Views.DetailsProps<ReadChannel>, "path">) => {
  const ch = Form.useFieldValue(path);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  if (!hasEntry(ch)) return null;
  const named = slave != null && entryAt(slave.pdos.inputs, ch) != null;
  return (
    <Form.Section title="Channel">
      <Task.ChannelField
        path={path.channel}
        namePath={path.name}
        rawPath={deep.variant(path, "type", "entry").raw}
        defaultName={named ? readChannelName(slave, { ...ch, name: "" }) : ""}
      />
    </Form.Section>
  );
};

/** The channels of the entry that the write channel at path has picked. */
const OutputChannels = ({
  path,
}: Pick<Task.Views.DetailsProps<WriteChannel>, "path">) => {
  const ch = Form.useFieldValue(path);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  if (!hasEntry(ch)) return null;
  const names =
    slave != null && entryAt(slave.pdos.outputs, ch) != null
      ? writeChannelNames(slave, {
          ...ch,
          cmdChannelName: "",
          stateChannelName: "",
        })
      : { cmd: "", state: "" };
  return (
    <>
      <Form.Section title="Command channel">
        <Task.ChannelField
          path={path.cmdChannel}
          namePath={path.cmdChannelName}
          defaultName={names.cmd}
        />
      </Form.Section>
      <Form.Section title="State channel">
        <Task.ChannelField
          path={path.stateChannel}
          namePath={path.stateChannelName}
          defaultName={names.state}
        />
      </Form.Section>
    </>
  );
};

/** The scale of the entry that the read channel at path has picked. */
const Scaling = ({ path }: Pick<Task.Views.DetailsProps<ReadChannel>, "path">) => {
  const ch = Form.useFieldValue(path);
  const channels = Form.useFieldValue(readPath.config.channels);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  if (!hasEntry(ch)) return null;
  const named = slave != null && entryAt(slave.pdos.inputs, ch) != null;
  const entry = deep.variant(path, "type", "entry");
  return (
    <Scale.Section
      path={entry.scale}
      rawPath={entry.raw}
      channel={ch.channel}
      defaultName={
        named ? readChannelName(slave, { ...ch, scale: undefined }) : getPortLabel(ch)
      }
      scales={Scale.keysOf(channels)}
      tareable
      skipped={ch.disabled}
    />
  );
};

export const ReadChannelDetails: FC<Task.Views.DetailsProps<ReadChannel>> = ({
  path,
}) => {
  const recalibrate = useRecalibrate(path);
  return (
    <ChannelDetails
      path={path}
      pdoType="inputs"
      schema={READ_CHANNEL_SCHEMAS.entry}
      onDeviceChange={recalibrate}
    >
      <ChannelSettings path={deep.variant(path, "type", "entry")} />
      <InputChannel path={path} />
      <Scaling path={path} />
    </ChannelDetails>
  );
};

export const WriteChannelDetails: FC<Task.Views.DetailsProps<WriteChannel>> = ({
  path,
}) => (
  <ChannelDetails
    path={path}
    pdoType="outputs"
    schema={WRITE_CHANNEL_SCHEMAS.entry}
    entryFields={
      <Form.NumericField
        path={deep.variant(path, "type", "entry").stopValue}
        label="Stop value"
      />
    }
  >
    <OutputChannels path={path} />
  </ChannelDetails>
);

interface DetailsTitleProps {
  path: deep.Target<Channel>;
  pdoType: PDOType;
}

const DetailsTitle: FC<DetailsTitleProps> = ({ path, pdoType }) => {
  const ch = Form.useFieldValue(path);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  let title = getPortLabel(ch);
  if (hasEntry(ch)) {
    const entry = entryAt(slave?.pdos[pdoType] ?? [], ch);
    if (entry != null)
      title = `${getEntryLabel(entry)} · ${ethercat.formatAddress(ch)}`;
  }
  return (
    <Text.Text weight={500} color={10} overflow="fade">
      {title}
    </Text.Text>
  );
};

export const ReadDetailsTitle: FC<Task.Views.DetailsProps<ReadChannel>> = (props) => (
  <DetailsTitle {...props} pdoType="inputs" />
);

export const WriteDetailsTitle: FC<Task.Views.DetailsProps<WriteChannel>> = (props) => (
  <DetailsTitle {...props} pdoType="outputs" />
);
