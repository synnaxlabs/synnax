// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { json, TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import { kafkaCluster } from "@/kafka/cluster";

/** The encodings of a record value. */
export const FORMATS = ["json", "schema_registry", "text", "binary"] as const;

export const formatZ = z.enum(FORMATS);

export type Format = z.infer<typeof formatZ>;

/** A topic of a cluster, as a browse command of the Kafka scan task sees it. */
export const topicZ = z.object({
  name: z.string(),
  partitions: z.number(),
  /** records is the number of records that the partitions hold. */
  records: z.number(),
  /** compacted is true when the cluster keeps only the newest record of each key. */
  compacted: z.boolean(),
  /** rate is the number of records per second over the last minute. */
  rate: z.number(),
  /** newest is the time of the newest record. Zero when the topic holds none. */
  newest: TimeStamp.z,
  /** format is the format of the newest record. Undefined when the topic holds none. */
  format: formatZ.optional(),
  /** readable is false when the cluster does not let the Core read the topic. */
  readable: z.boolean(),
  /**
   * error says why the browse could not read the offsets or the newest record of a
   * partition of the topic. Empty when it read each partition.
   */
  error: z.string(),
});

export interface Topic extends z.infer<typeof topicZ> {}

/** The data that answers a browse command of the Kafka scan task. */
export const browseResultZ = z.object({
  /** topics are the topics of the cluster, sorted by name. */
  topics: z.array(topicZ),
  /** truncated is true when the topics do not all fit in the answer. */
  truncated: z.boolean(),
});

export interface BrowseResult extends z.infer<typeof browseResultZ> {}

/** The arguments of a sample command of the Kafka scan task. */
export const sampleArgsZ = z.object({
  /** cluster is the key of the cluster. */
  cluster: kafkaCluster.keyZ,
  /** topics are the topics to read. */
  topics: z.array(z.string()),
  /** count is the most records to read from each topic. Defaults to 100. */
  count: z.number().optional(),
  /**
   * newest is true to read only the newest records of each partition, and to list the
   * records of each topic newest first.
   */
  newest: z.boolean().optional(),
});

export interface SampleArgs extends z.input<typeof sampleArgsZ> {}

export const headerZ = z.object({ key: z.string(), value: z.string() });

export interface Header extends z.infer<typeof headerZ> {}

/** A record that a sample read from a topic. */
export const sampledRecordZ = z.object({
  partition: z.number(),
  offset: z.number(),
  key: z.string(),
  time: TimeStamp.z,
  headers: z.array(headerZ),
  /** format is the format of the whole record value. */
  format: formatZ,
  /**
   * payload is the start of the record value, from at most 16 KiB: text when format is
   * json or text, and hex digits otherwise.
   */
  payload: z.string(),
  /** truncated is true when the Core cut the record value at the sample limit. */
  truncated: z.boolean().default(false),
});

export interface SampledRecord extends z.infer<typeof sampledRecordZ> {}

/** The records that a sample read from one topic, and the shapes of their values. */
export const sampledTopicZ = z.object({
  topic: z.string(),
  /**
   * records are the records read, sorted by partition and offset, or newest first when
   * the sample reads the newest records.
   */
  records: z.array(sampledRecordZ),
  /** shapes group the records read by the set of fields that their values hold. */
  shapes: z.array(json.shapeZ),
  /**
   * error says why the sample could not read the topic, or all of the records that it
   * asked for. Empty when it read them.
   */
  error: z.string(),
  /** missing is true when the topic does not exist. */
  missing: z.boolean(),
});

export interface SampledTopic extends z.infer<typeof sampledTopicZ> {}

/** The data that answers a sample command of the Kafka scan task. */
export const sampleResultZ = z.object({
  /** topics are the samples, in the order of the topics of the arguments. */
  topics: z.array(sampledTopicZ),
  /**
   * truncated is true when the answer leaves out records to fit in 1 MiB of JSON, or
   * when the sample left out records past 16 MiB of record keys, values, and headers.
   * A newest sample also sets it when a partition holds records older than the ones it
   * reads. The shapes come from every record that the sample holds.
   */
  truncated: z.boolean(),
});

export interface SampleResult extends z.infer<typeof sampleResultZ> {}
