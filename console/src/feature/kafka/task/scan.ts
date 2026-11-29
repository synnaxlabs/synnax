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

import { Device } from "@/feature/kafka/device";
import type { ICD } from "@/platform/icd";

const TIMEOUT = TimeSpan.seconds(25);

/**
 * @returns the data that answers a command of the Kafka scan task.
 * @throws when the scan task fails the command.
 */
const execute = async (
  client: Synnax,
  device: Device.Device,
  type: string,
  args: record.Unknown,
): Promise<unknown> => {
  const scanTask = await client.tasks.retrieve({
    type: Device.SCAN_TYPE,
    rack: device.rack,
    one: true,
    schemas: Device.SCAN_SCHEMAS,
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
  device: Device.Device,
): Promise<kafka.BrowseResult> =>
  kafka.browseResultZ.parse(
    await execute(client, device, "browse", { device: device.key }),
  );

/**
 * @returns the sample of topic that the Kafka scan task reads from a cluster.
 * @param newest - True to read only the newest records, newest first.
 * @throws when the scan task fails the command.
 */
const sample = async (
  client: Synnax,
  device: Device.Device,
  topic: string,
  newest?: boolean,
): Promise<kafka.SampleResult> => {
  const args = kafka.sampleArgsZ.parse({ device: device.key, topics: [topic], newest });
  return kafka.sampleResultZ.parse(await execute(client, device, "sample", args));
};

/**
 * @returns the records that the Kafka scan task reads from a topic of a cluster, and
 * the shapes of their values. The error of the result says why it read fewer records
 * than it asked for.
 * @throws when the scan task fails the command.
 */
export const sampleTopic = async (
  client: Synnax,
  device: Device.Device,
  topic: string,
): Promise<kafka.SampledTopic> => (await sample(client, device, topic)).topics[0];

/**
 * @returns the newest record with key that a sample of the newest records of topic
 * reads, or null when it reads none. An empty key matches every record.
 * @throws when the topic does not exist, when the sample could not read it, or when the
 * answer left out records that could hold the key.
 */
export const lastRecord = async (
  client: Synnax,
  device: Device.Device,
  topic: string,
  key: string,
): Promise<ICD.Sample | null> => {
  const {
    topics: [{ records, missing, error }],
    truncated,
  } = await sample(client, device, topic, true);
  const last = records.find((r) => key === "" || r.key === key);
  if (last != null) {
    const { time, format, payload } = last;
    // A schema registry value comes as hex, as a binary one does.
    return { time, format: format === "schema_registry" ? "binary" : format, payload };
  }
  if (missing) throw new Error(`Topic ${topic} does not exist.`);
  if (error !== "") throw new Error(error);
  if (truncated)
    throw new Error(
      key === ""
        ? `The newest record of ${topic} does not fit.`
        : `Key ${key} is not in the newest records of ${topic} that fit.`,
    );
  return null;
};
