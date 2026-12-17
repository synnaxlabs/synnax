// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { kafka, Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import {
  READ_SCHEMAS,
  READ_TYPE,
  type ReadSchemas,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteSchemas,
} from "@/feature/kafka/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

const DEFAULT_READ_NAME = "Kafka read task";

const DEFAULT_WRITE_NAME = "Kafka write task";

/**
 * @returns the given cluster or, with no cluster and no config, the only cluster if
 * exactly one exists.
 */
const clusterOf = async (
  client: Synnax,
  deviceKey: kafka.cluster.Key | undefined,
  config: unknown,
): Promise<kafka.cluster.Key | undefined> => {
  if (deviceKey != null || config != null) return deviceKey;
  const clusters = await client.kafka.clusters.retrieve({ limit: 2 });
  return clusters.length === 1 ? clusters[0].key : undefined;
};

const getReadInitialValues: Task.GetInitialValues<ReadSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = READ_SCHEMAS.config.parse(config ?? {});
  const cluster = await clusterOf(client, deviceKey, config);
  if (cluster != null) cfg.device = cluster;
  return { name: DEFAULT_READ_NAME, type: READ_TYPE, config: cfg };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues: getReadInitialValues,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: DEFAULT_READ_NAME,
  label: "Read",
  icon: <Icon.Logo.Kafka />,
  useOnSelect: useCreateRead,
};

const getWriteInitialValues: Task.GetInitialValues<WriteSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = WRITE_SCHEMAS.config.parse(config ?? {});
  const cluster = await clusterOf(client, deviceKey, config);
  if (cluster != null) cfg.device = cluster;
  return { name: DEFAULT_WRITE_NAME, type: WRITE_TYPE, config: cfg };
};

export const useCreateWrite = Task.createUseCreate({
  getInitialValues: getWriteInitialValues,
});

export const WriteSelectable: Selector.Selectable = {
  type: WRITE_TYPE,
  title: "Kafka write task",
  label: "Write",
  icon: <Icon.Logo.Kafka />,
  useOnSelect: useCreateWrite,
};
