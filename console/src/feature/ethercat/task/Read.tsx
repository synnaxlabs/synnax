// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ethercat/device";
import {
  useRetrieve,
  useRetrieveByKeys,
  useRetrieveOnRack,
} from "@/feature/ethercat/slave/queries";
import { AddSlaveEntriesItem } from "@/feature/ethercat/task/AddSlaveEntriesItem";
import {
  ReadChannelDetails,
  ReadDetailsTitle,
} from "@/feature/ethercat/task/ChannelDetails";
import { ChannelUsage } from "@/feature/ethercat/task/ChannelUsage";
import { slavesZ } from "@/feature/ethercat/task/checks";
import {
  fillStartupParameters,
  retrieveSlaves,
} from "@/feature/ethercat/task/configure";
import { createSlaveReadChannel } from "@/feature/ethercat/task/create";
import { PortLabel } from "@/feature/ethercat/task/PortLabel";
import {
  createReadChannel,
  deployReadConfigZ,
  entryAt,
  hasEntry,
  READ_SCHEMAS,
  type ReadChannel,
  readChannelName,
  type ReadSchemas,
} from "@/feature/ethercat/task/types";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const Properties = () => (
  <>
    <Flex.Box x grow wrap>
      <Task.Fields.SampleRate />
      <Task.Fields.StreamRate />
    </Flex.Box>
    <Task.FolderField />
  </>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  const defaultName = Task.usePlannedChannelName(
    entry.channel,
    slave != null &&
      Device.isConfigured(slave) &&
      hasEntry(ch) &&
      entryAt(slave.pdos.inputs, ch) != null
      ? readChannelName(slave, ch)
      : undefined,
  );
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      nameDirection="y"
      port={<PortLabel ch={ch} entries={slave?.pdos.inputs ?? []} />}
      path={entry}
      channel={ch.channel}
      defaultName={defaultName}
      selectable
      skipped={ch.disabled}
      warned={!ch.disabled && slave != null && Device.needsSetup(slave)}
      portMaxChars={20}
    />
  );
};

const channelDetails = Component.renderProp(ReadChannelDetails);

const detailsTitle = Component.renderProp(ReadDetailsTitle);

const listItem = Component.renderProp(ChannelListItem);

const ContextMenuItems = (props: Task.ContextMenuItemProps<ReadChannel>) => (
  <>
    <AddSlaveEntriesItem
      {...props}
      path={path.config.channels}
      pdoType="inputs"
      createChannel={createSlaveReadChannel}
    />
    {Task.readChannelContextMenuItem(props)}
  </>
);

const contextMenuItems = Component.renderProp(ContextMenuItems);

const Form: FC = () => {
  const { data: slaves } = useRetrieveByKeys(
    Task.useChannelDeviceKeys(path.config.channels),
  );
  const onRack = useRetrieveOnRack(slaves?.[0]?.rack).data;
  PForm.useCheck(path.config, slavesZ("inputs", slaves ?? [], onRack ?? []));
  return (
    <Flex.Box y grow empty>
      <Task.Views.ListAndDetails<ReadChannel>
        path={path.config.channels}
        listItem={listItem}
        details={channelDetails}
        detailsTitle={detailsTitle}
        createChannel={createReadChannel}
        contextMenuItems={contextMenuItems}
        resolve={null}
        tareable
      />
      <ChannelUsage path={path.config.channels} />
    </Flex.Box>
  );
};

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  const slaves = await retrieveSlaves(client, "inputs", config);
  const startupParameters = fillStartupParameters(
    slaves,
    config.channels,
    config.startupParameters,
  );
  return [{ ...config, startupParameters }, slaves[0].rack];
};

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(path.config.channels)), {
    deploysDevice: true,
  });

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "ethercat_read",
  onConfigure,
  useRedeployTooltip,
});
