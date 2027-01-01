// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { mqtt, Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import {
  EDGE_SCHEMAS,
  EDGE_TYPE,
  type EdgeSchemas,
  READ_SCHEMAS,
  READ_TYPE,
  type ReadSchemas,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteSchemas,
} from "@/feature/mqtt/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

const DEFAULT_READ_NAME = "MQTT read task";
const DEFAULT_WRITE_NAME = "MQTT write task";

/**
 * @returns the given broker or, with no broker and no config, the only broker if
 * exactly one exists.
 */
const brokerOf = async (
  client: Synnax,
  deviceKey: mqtt.broker.Key | undefined,
  config: unknown,
): Promise<mqtt.broker.Key | undefined> => {
  if (deviceKey != null || config != null) return deviceKey;
  const brokers = await client.mqtt.brokers.retrieve({ limit: 2 });
  return brokers.length === 1 ? brokers[0].key : undefined;
};

const getReadInitialValues: Task.GetInitialValues<ReadSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = READ_SCHEMAS.config.parse(config ?? {});
  const broker = await brokerOf(client, deviceKey, config);
  if (broker != null) cfg.device = broker;
  return { name: DEFAULT_READ_NAME, type: READ_TYPE, config: cfg };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues: getReadInitialValues,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: DEFAULT_READ_NAME,
  label: "Read",
  icon: <Icon.Logo.MQTT />,
  useOnSelect: useCreateRead,
};

const getWriteInitialValues: Task.GetInitialValues<WriteSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = WRITE_SCHEMAS.config.parse(config ?? {});
  const broker = await brokerOf(client, deviceKey, config);
  if (broker != null) cfg.device = broker;
  return { name: DEFAULT_WRITE_NAME, type: WRITE_TYPE, config: cfg };
};

export const useCreateWrite = Task.createUseCreate({
  getInitialValues: getWriteInitialValues,
});

export const WriteSelectable: Selector.Selectable = {
  type: WRITE_TYPE,
  title: DEFAULT_WRITE_NAME,
  label: "Write",
  icon: <Icon.Logo.MQTT />,
  useOnSelect: useCreateWrite,
};

const getEdgeInitialValues: Task.GetInitialValues<EdgeSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = EDGE_SCHEMAS.config.parse(config ?? {});
  const broker = await brokerOf(client, deviceKey, config);
  if (broker != null) cfg.device = broker;
  return { name: "Sparkplug edge node", type: EDGE_TYPE, config: cfg };
};

export const useCreateEdge = Task.createUseCreate({
  getInitialValues: getEdgeInitialValues,
});

export const EdgeSelectable: Selector.Selectable = {
  type: EDGE_TYPE,
  title: "Sparkplug edge node",
  icon: <Icon.Logo.MQTT />,
  useOnSelect: useCreateEdge,
};
