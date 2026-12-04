// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, status, type Synnax } from "@synnaxlabs/client";
import { type record, TimeSpan } from "@synnaxlabs/x";

import { SCAN_SCHEMAS, SCAN_TYPE } from "@/feature/kafka/cluster/scan";
import type { ICD } from "@/platform/icd";

const TIMEOUT = TimeSpan.seconds(25);

/** The cluster that a command of the Kafka scan task reads. */
export type Target = Pick<kafka.cluster.Cluster, "key" | "rack">;

/**
 * @returns the data that answers a command of the Kafka scan task.
 * @throws when the scan task fails the command.
 */
const execute = async (
  client: Synnax,
  cluster: Target,
  type: string,
  args: record.Unknown,
): Promise<unknown> => {
  const scanTask = await client.tasks.retrieve({
    type: SCAN_TYPE,
    rack: cluster.rack,
    one: true,
    schemas: SCAN_SCHEMAS,
  });
  const res = await scanTask.executeCommandSync({ type, timeout: TIMEOUT, args });
  if (res.variant !== "success") throw status.toError(res);
  return res.details?.data;
};

/**
 * @returns the topics of a cluster, other than internal topics, sorted by name.
 * @throws when the scan task fails the command.
 */
export const browseTopics = async (
  client: Synnax,
  cluster: Target,
): Promise<kafka.BrowseResult> =>
  kafka.browseResultZ.parse(
    await execute(client, cluster, "browse", { cluster: cluster.key }),
  );

/** The most records that the Core reads in a sample of a topic. */
const MAX_SAMPLE_COUNT = 1000;

/**
 * @returns the sample that the Kafka scan task reads from a cluster.
 * @throws when the scan task fails the command.
 */
const sample = async (
  client: Synnax,
  cluster: Target,
  args: Omit<kafka.SampleArgs, "cluster">,
): Promise<kafka.SampleResult> => {
  const parsed = kafka.sampleArgsZ.parse({ ...args, cluster: cluster.key });
  return kafka.sampleResultZ.parse(await execute(client, cluster, "sample", parsed));
};

/**
 * @returns the records that the Kafka scan task reads from a topic of a cluster, and
 * the shapes of their values. The error of the result says why it read fewer records
 * than it asked for.
 * @throws when the scan task fails the command.
 */
export const sampleTopic = async (
  client: Synnax,
  cluster: Target,
  topic: string,
): Promise<kafka.SampledTopic> =>
  (await sample(client, cluster, { topics: [topic] })).topics[0];

/**
 * @returns the newest record with key in a sample of the newest records of topic, or
 * null when the topic holds none. An empty key matches each record whose key is not in
 * claimed, as the read task routes records.
 * @param claimed - The record keys that the other enabled records of topic read.
 * @throws when the topic does not exist, when the sample could not read it, or when the
 * answer left out records that could hold the key.
 */
export const lastRecord = async (
  client: Synnax,
  cluster: Target,
  topic: string,
  key: string,
  claimed: readonly string[] = [],
): Promise<ICD.Sample | null> => {
  const {
    topics: [{ records, missing, error }],
    truncated,
  } = await sample(client, cluster, {
    topics: [topic],
    newest: true,
    count: MAX_SAMPLE_COUNT,
  });
  const last = records.find((r) =>
    key === "" ? !claimed.includes(r.key) : r.key === key,
  );
  if (last != null)
    return {
      time: last.time,
      // A schema registry value comes as hex, as a binary one does.
      format: last.format === "schema_registry" ? "binary" : last.format,
      payload: last.payload,
      truncated: last.truncated,
    };
  if (missing) throw new Error(`Topic ${topic} does not exist.`);
  if (error !== "") throw new Error(error);
  if (!truncated) return null;
  if (records.length === 0)
    throw new Error(`The newest record of ${topic} does not fit.`);
  throw new Error(
    key === ""
      ? `Other records read each of the newest records of ${topic} that a sample reads.`
      : `Key ${key} is not in the newest records of ${topic} that a sample reads.`,
  );
};
