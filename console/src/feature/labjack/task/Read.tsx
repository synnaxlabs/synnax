// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, labjack, NotFoundError } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, errors, id, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/labjack/device";
import {
  mux80AddressLinesZ,
  thermocoupleRateZ,
  uniqueTerminalsZ,
} from "@/feature/labjack/task/checks";
import {
  convertPortTypeToReadChannelType,
  convertReadChannelTypeToPortType,
} from "@/feature/labjack/task/convertChannelTypeToPortType";
import { Port } from "@/feature/labjack/task/port";
import { PortField } from "@/feature/labjack/task/PortField";
import { maxTerminalChars, terminalOf } from "@/feature/labjack/task/ports";
import { PortsView } from "@/feature/labjack/task/PortsView";
import { FORMS } from "@/feature/labjack/task/ReadChannelForms";
import {
  READ_CHANNEL_TYPE_ITEMS,
  READ_CHANNEL_TYPE_NAMES,
  SelectReadChannelTypeField,
} from "@/feature/labjack/task/SelectReadChannelTypeField";
import {
  createReadChannel,
  deployReadConfigZ,
  READ_CHANNEL_SCHEMAS,
  READ_SCHEMAS,
  type ReadChannel,
  type ReadSchemas,
  type TemperatureUnits,
} from "@/feature/labjack/task/types";
import { useConfigure } from "@/feature/labjack/task/useConfigure";
import { Device as PlatformDevice } from "@/platform/device";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<ReadSchemas>>();

const portOf = (c: ReadChannel): string =>
  `${convertReadChannelTypeToPortType(c.type)}/${c.port}`;

const Properties = () => (
  <>
    <Device.Select />
    <Flex.Box x wrap>
      <Task.Fields.SampleRate />
      <Task.Fields.StreamRate />
    </Flex.Box>
  </>
);

/** The name a channel shows by: its own, or the one configuring the task gives it. */
const channelName = (
  { name, port }: Pick<ReadChannel, "name" | "port">,
  identifier: string,
): string => (primitive.isNonZero(name) ? name : `${identifier}_${port}`);

interface ChannelListItemProps extends Task.ChannelListItemProps {
  model: Device.Model;
  /** The device's identifier, escaped for channel names. */
  identifier: string;
}

const ChannelListItem = ({ model, identifier, ...rest }: ChannelListItemProps) => {
  const entry = root.config.channels[rest.itemKey];
  const channel = PForm.useFieldValue(entry.channel);
  const name = PForm.useFieldValue(entry.name);
  const port = PForm.useFieldValue(entry.port);
  const skipped = Task.useSkipped(root.config.channels, rest.itemKey, portOf);
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...rest}
      port={terminalOf(model, port)}
      path={entry}
      channel={channel}
      defaultName={channelName({ name, port }, identifier)}
      skipped={skipped}
      portMaxChars={maxTerminalChars(model)}
    />
  );
};

interface DetailsTitleProps extends Task.Views.DetailsProps<ReadChannel> {
  model: Device.Model;
}

const DetailsTitle = ({ path, model }: DetailsTitleProps) => {
  const port = PForm.useFieldValue(path.port);
  const type = PForm.useFieldValue(path.type);
  return (
    <Task.Views.ItemLabel kind={READ_CHANNEL_TYPE_NAMES[type]}>
      Port {terminalOf(model, port)}
    </Task.Views.ItemLabel>
  );
};

const TEMPERATURE_UNITS: Record<TemperatureUnits, string> = {
  C: "°C",
  F: "°F",
  K: "K",
};

interface ScalingProps {
  path: deep.Path<ReadChannel>;
  identifier: string;
}

/** The scale of the channel at path. A digital channel takes none. */
const Scaling = ({ path, identifier }: ScalingProps) => {
  const ch = PForm.useFieldValue(path);
  const scales = Scale.keysOf(PForm.useFieldValue(root.config.channels));
  const shared = {
    channel: ch.channel,
    defaultName: channelName(ch, identifier),
    scales,
    tareable: true,
    skipped: ch.disabled,
  };
  switch (ch.type) {
    case "analog":
      return (
        <Scale.Section
          path={deep.variant(path, "type", ch.type).scale}
          rawPath={deep.variant(path, "type", ch.type).raw}
          unit="V"
          range={{ lower: -ch.range, upper: ch.range }}
          {...shared}
        />
      );
    case "thermocouple":
      return (
        <Scale.Section
          path={deep.variant(path, "type", ch.type).scale}
          rawPath={deep.variant(path, "type", ch.type).raw}
          unit={TEMPERATURE_UNITS[ch.units]}
          {...shared}
        />
      );
    case "digital":
      return null;
  }
};

interface ChannelDetailsProps extends Task.Views.DetailsProps<ReadChannel> {
  device: Device.View;
}

const ChannelDetails = ({ path, device }: ChannelDetailsProps) => {
  const { model } = device;
  const identifier = channel.escapeInvalidName(device.identifier);
  const ch = PForm.useFieldValue(path);
  const TypeForm = FORMS[model][ch.type];
  return (
    <PForm.Sections>
      <PForm.Section title="Source">
        <SelectReadChannelTypeField
          path={path.type}
          inputProps={{ children: READ_CHANNEL_TYPE_ITEMS[model] }}
          onChange={(value, { get, set }) => {
            if (value == null) return;
            const prevType = get(path.type).value;
            if (prevType === value) return;
            const next = createReadChannel(value);
            const prevParent = get(path).value;
            const schema = READ_CHANNEL_SCHEMAS[value];
            const nextParent = deep.overrideValidItems(next, prevParent, schema);
            const prevPortType = convertReadChannelTypeToPortType(prevType);
            const nextPortType = convertReadChannelTypeToPortType(value);
            let nextPort = nextParent.port;
            if (prevPortType !== nextPortType) {
              const others = get(root.config.channels).value.filter(
                ({ key }) => key !== prevParent.key,
              );
              nextPort = (
                Port.getOpen(others, model, [nextPortType]) ??
                Device.PORTS[model][nextPortType][0]
              ).key;
            }
            set(path, {
              ...nextParent,
              type: next.type,
              port: nextPort,
            } as ReadChannel);
          }}
        />
        <PortField<ReadChannel>
          path={path}
          channelsPath={root.config.channels}
          model={model}
          type={convertReadChannelTypeToPortType(ch.type)}
          name={(c) => channelName(c, identifier)}
        />
      </PForm.Section>
      {TypeForm != null && (
        <PForm.Section title="Signal">
          <TypeForm deviceModel={model} path={path} />
        </PForm.Section>
      )}
      <Scaling path={path} identifier={identifier} />
    </PForm.Sections>
  );
};

/**
 * Creates a channel on the port. It copies the template when the template's type fits
 * the port, which keeps a thermocouple a thermocouple on an AI port.
 */
const createChannelOn = (
  port: Device.AIPort | Device.DIPort,
  template?: ReadChannel,
): ReadChannel => {
  const type =
    template != null && convertReadChannelTypeToPortType(template.type) === port.type
      ? template.type
      : convertPortTypeToReadChannelType(port.type);
  const zero = createReadChannel(type);
  const next: ReadChannel = {
    ...(template == null
      ? zero
      : Task.unbindRead(
          deep.overrideValidItems(zero, template, READ_CHANNEL_SCHEMAS[type]),
        )),
    key: id.create(),
    name: "",
    port: port.key,
  };
  // A differential copy reads against the pair of its own port.
  if ("negChan" in next && next.negChan != null)
    next.negChan = Device.negativeChannelOf(port.key) ?? undefined;
  return next;
};

/**
 * Creates a copy of the channel with the key, or an analog channel without one, on the
 * lowest free port of its type, then of the other type. Null when the channel to copy
 * is gone or every port is taken.
 */
const createNextChannel = (
  channels: ReadChannel[],
  model: Device.Model,
  copy?: string,
): ReadChannel | null => {
  const template = copy == null ? undefined : channels.find(({ key }) => key === copy);
  if (copy != null && template == null) return null;
  const preferred =
    template == null
      ? Device.AI_PORT_TYPE
      : convertReadChannelTypeToPortType(template.type);
  const backup =
    preferred === Device.DI_PORT_TYPE ? Device.AI_PORT_TYPE : Device.DI_PORT_TYPE;
  const port = Port.getOpen(channels, model, [preferred, backup]);
  return port == null ? null : createChannelOn(port, template);
};

interface ChannelsFormProps {
  device: Device.View;
}

const ChannelsForm = ({ device }: ChannelsFormProps) => {
  const { model } = device;
  const identifier = channel.escapeInvalidName(device.identifier);
  const properties = Device.useProperties(device.key);
  PForm.useCheck(root.config, uniqueTerminalsZ(model));
  PForm.useCheck(root.config, thermocoupleRateZ(model));
  PForm.useCheck(root.config, mux80AddressLinesZ(model));
  const createChannel = (channels: ReadChannel[], copy?: string) =>
    createNextChannel(channels, model, copy);
  const listItem = ({ key, ...p }: Task.ChannelListItemProps) => (
    <ChannelListItem key={key} {...p} model={model} identifier={identifier} />
  );
  const details = (p: Task.Views.DetailsProps<ReadChannel>) => (
    <ChannelDetails {...p} device={device} />
  );
  const resolve = (c: ReadChannel) => {
    if (properties == null) return null;
    return {
      channel:
        properties[convertReadChannelTypeToPortType(c.type)].channels[c.port] ?? 0,
    };
  };
  const detailsTitle = (p: Task.Views.DetailsProps<ReadChannel>) => (
    <DetailsTitle {...p} model={model} />
  );
  const ports = (p: Task.Views.PortsProps<ReadChannel>) => (
    <PortsView<ReadChannel, Device.AIPort | Device.DIPort>
      {...p}
      model={model}
      ports={[
        ...Device.PORTS[model][Device.AI_PORT_TYPE],
        ...Device.PORTS[model][Device.DI_PORT_TYPE],
      ]}
      create={(channels, port) =>
        createChannelOn(
          port,
          channels.find((c) => convertReadChannelTypeToPortType(c.type) === port.type),
        )
      }
      name={(c) => channelName(c, identifier)}
    />
  );
  return (
    <Task.Views.ListAndDetails<ReadChannel>
      path={root.config.channels}
      listItem={listItem}
      details={details}
      detailsTitle={detailsTitle}
      createChannel={createChannel}
      tareable
      contextMenuItems={Task.readChannelContextMenuItem}
      resolve={resolve}
      ports={ports}
    />
  );
};

const Form: FC = PlatformDevice.wrapTaskForm({
  use: Device.useView,
  resourceID: labjack.device.resourceID,
  useConfigure,
  useNoneSelected: Device.useNoneSelected,
  Content: ChannelsForm,
});

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (
  client,
  config,
  _name,
  _key,
  openProject,
) => {
  const dev = await Device.retrieveTarget(client, config.device);
  const before = deep.copy(dev.properties);
  PlatformDevice.checkConfigured(dev);
  Task.assertPasses(uniqueTerminalsZ(dev.model), config);
  Task.assertPasses(thermocoupleRateZ(dev.model), config);
  Task.assertPasses(mux80AddressLinesZ(dev.model), config);
  const identifier = channel.escapeInvalidName(dev.properties.identifier);
  // A newly stored port takes its terminal from the other ports, so a disabled channel
  // gets no channel where an enabled channel uses the terminal.
  const enabled = new Set(
    config.channels
      .filter(({ disabled }) => !disabled)
      .map(({ port }) => terminalOf(dev.model, port)),
  );
  const toCreate: ReadChannel[] = [];
  for (const c of Task.firstPerPort(config.channels, portOf)) {
    const type = convertReadChannelTypeToPortType(c.type);
    const existing = dev.properties[type].channels[c.port];
    if (c.disabled && enabled.has(terminalOf(dev.model, c.port))) continue;
    if (primitive.isZero(existing)) toCreate.push(c);
    else
      try {
        await client.channels.retrieve(existing);
      } catch (e) {
        if (NotFoundError.matches(e)) toCreate.push(c);
        else throw errors.fromUnknown(e);
      }
  }
  if (toCreate.length > 0)
    await Task.withNewChannels(client, async (create) => {
      const channels = await Device.createChannels(
        client,
        create,
        toCreate.map(({ name, port, type }) => ({
          name,
          defaultName: channelName({ name: "", port }, identifier),
          dataType: type === "digital" ? "uint8" : "float32",
        })),
        dev.properties,
        openProject,
      );
      channels.forEach((c, i) => {
        const type = convertReadChannelTypeToPortType(toCreate[i].type);
        dev.properties[type].channels[toCreate[i].port] = c.key;
      });
      await Device.writeProperties(client, dev.key, before, dev.properties);
    });

  config.channels.forEach(
    (c) =>
      (c.channel =
        dev.properties[convertReadChannelTypeToPortType(c.type)].channels[c.port] ?? 0),
  );
  return [config, dev.rack];
};

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(root.config.channels)));

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "labjack_read",
  onConfigure,
  inputs: ({ channels }) => Task.readInputs(channels),
  useRedeployTooltip,
});
