// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { id } from "@synnaxlabs/x";

import {
  type Channel,
  READ_SCHEMAS,
  READ_TYPE,
  type ReadChannel,
  type ReadSchemas,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteChannel,
  type WriteSchemas,
} from "@/feature/logix/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

// A controller holds its whole connection, so every controller is configured.
const retrieveDevices: Task.CreateUseCreateParams["retrieveDevices"] = async (
  client,
  { rack, limit },
) =>
  (
    await client.logix.controllers.retrieve(
      rack == null ? { limit } : { where: { rack: { eq: rack } }, limit },
    )
  ).map(({ key }) => ({ key, configured: true }));

// No tag is a safe guess, so a new channel copies only the data type of another one.
const newChannel = <C extends Channel>(channels: C[], copy?: string) => ({
  key: id.create(),
  dataType: Task.channelToCopy(channels, copy)?.dataType,
});

/** @returns a new read, with the data type of the channel at copy or the last one. */
export const createReadChannel = (
  channels: ReadChannel[],
  copy?: string,
): ReadChannel => logix.readChannelZ.parse(newChannel(channels, copy));

/** @returns a new write, with the data type of the channel at copy or the last one. */
export const createWriteChannel = (
  channels: WriteChannel[],
  copy?: string,
): WriteChannel => logix.writeChannelZ.parse(newChannel(channels, copy));

const getReadInitialValues: Task.GetInitialValues<ReadSchemas> = ({ deviceKey }) => {
  const config = READ_SCHEMAS.config.parse({ channels: [createReadChannel([])] });
  if (deviceKey != null) config.device = deviceKey;
  return { name: "Allen-Bradley read task", type: READ_TYPE, config };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues: getReadInitialValues,
  retrieveDevices,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: "Allen-Bradley read task",
  label: "Read",
  icon: <Icon.Logo.Rockwell />,
  useOnSelect: useCreateRead,
};

const getWriteInitialValues: Task.GetInitialValues<WriteSchemas> = ({ deviceKey }) => {
  const config = WRITE_SCHEMAS.config.parse({ channels: [createWriteChannel([])] });
  if (deviceKey != null) config.device = deviceKey;
  return { name: "Allen-Bradley write task", type: WRITE_TYPE, config };
};

export const useCreateWrite = Task.createUseCreate({
  getInitialValues: getWriteInitialValues,
  retrieveDevices,
});

export const WriteSelectable: Selector.Selectable = {
  type: WRITE_TYPE,
  title: "Allen-Bradley write task",
  label: "Write",
  icon: <Icon.Logo.Rockwell />,
  useOnSelect: useCreateWrite,
};
