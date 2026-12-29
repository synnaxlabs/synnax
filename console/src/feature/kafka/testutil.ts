// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { startRackHeartbeat } from "@synnaxlabs/client/testutil";
import { type kafka, rack, type Synnax, type task } from "@synnaxlabs/client";
import type { json, payload } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { onTestFinished } from "vitest";

import { Cluster } from "@/feature/kafka/cluster";

export interface CreateKafkaClusterOptions {
  reads?: kafka.cluster.Read[];
}

/** Creates a Kafka cluster on a new rack that runs Kafka, on the live Core. */
export const createKafkaCluster = async (
  client: Synnax,
  { reads }: CreateKafkaClusterOptions = {},
): Promise<kafka.cluster.Cluster> =>
  await client.kafka.clusters.create({
    rack: (await createRack(client)).key,
    name: uniqueName("kafka_cluster"),
    brokers: [{ host: "localhost", port: 9092 }],
    reads,
  });

/** Creates a Kafka scan task on the rack of a cluster, with a heartbeat. */
export const createScanTask = async (
  client: Synnax,
  { rack }: Pick<kafka.cluster.Cluster, "rack">,
): Promise<task.Task> => {
  const rck = await client.racks.retrieve({ key: rack });
  onTestFinished(await startRackHeartbeat(client, rck));
  return await rck.createTask({
    name: uniqueName("kafka_scan"),
    type: Cluster.SCAN_TYPE,
    config: {},
  });
};

/** @returns a topic of a cluster as a browse lists it, holding ten JSON records. */
export const listTopic = (name: string, overrides: object = {}) => ({
  name,
  partitions: 1,
  records: 10,
  compacted: false,
  rate: 0,
  newest: 0,
  format: "json",
  readable: true,
  error: "",
  ...overrides,
});

/** @returns the data of a browse that lists the topics. */
export const browseOf = (...topics: object[]) => ({ topics, truncated: false });

/** @returns the data of a sample of a topic that read values of the shapes. */
export const sampleOfTopic = (topic: string, ...shapes: object[]) => ({
  topics: [{ topic, records: [], shapes, error: "", missing: false }],
  truncated: false,
});

/** @returns a field of a sampled shape. */
export const createInferredField = (
  pointer: string,
  kind: payload.Kind,
  type: "number" | "boolean" | "string",
  timeFormat?: payload.TimeFormat,
): json.InferredField => ({
  pointer,
  kind,
  type,
  timeFormat,
  enumLabels: [],
  optional: false,
  sample: "",
  constant: false,
});

/** Creates a rack that runs the Kafka integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("kafka_rack"),
    integrations: [rack.integrationZ.enum.kafka],
  });

/** Creates a typed Kafka cluster on the live Core. */
export const createTypedCluster = async (
  client: Synnax,
  rack: rack.Key,
  overrides: Partial<kafka.cluster.New> = {},
): Promise<kafka.cluster.Cluster> =>
  await client.kafka.clusters.create({
    rack,
    name: uniqueName("kafka_cluster"),
    brokers: [{ host: "kafka.example.com" }],
    ...overrides,
  });
