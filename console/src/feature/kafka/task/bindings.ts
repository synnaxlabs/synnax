// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type icd, kafka, type Synnax } from "@synnaxlabs/client";

import { sourceKey } from "@/feature/kafka/task/additions";
import { ICD } from "@/platform/icd";
import type { Task } from "@/platform/task";

/** A channel that a task reads from a pointer of a message of a record of a topic. */
export interface ReadBinding {
  topic: string;
  /** The Kafka key of the records, or "" for the records that no other key claims. */
  recordKey: string;
  message: icd.MessageKey;
  pointer: string;
  channel: channel.Key;
}

const storedKeyOf = ({
  topic,
  recordKey,
  message,
}: Pick<kafka.cluster.Read, "topic" | "recordKey" | "message">): string =>
  ICD.Stored.key(sourceKey(topic, recordKey ?? ""), message);

/**
 * @returns the channels that the cluster binds to the messages of records, in the form
 * of the read properties of a device: by the key of a record and a message, then by
 * pointer. A message gets the reads on the index of its first read. The first read of
 * a pointer wins.
 */
export const storedOf = ({
  reads,
}: Pick<kafka.cluster.Cluster, "reads">): Record<string, Task.ReadChannelProps> => {
  const stored: Record<string, Task.ReadChannelProps> = {};
  for (const { pointer, index, channel, ...rest } of reads) {
    const key = storedKeyOf(rest);
    stored[key] ??= { index, channels: {} };
    if (stored[key].index === index) stored[key].channels[pointer] ??= channel;
  }
  return stored;
};

const readID = ({
  topic,
  recordKey,
  message,
  pointer,
}: Pick<kafka.cluster.Read, "topic" | "recordKey" | "message" | "pointer">): string =>
  JSON.stringify([topic, recordKey ?? null, message, pointer]);

const readValue = (read: kafka.cluster.Read): string =>
  JSON.stringify([readID(read), read.index, read.channel]);

/**
 * Stores the read bindings of a task on its cluster. A binding replaces the stored read
 * of its channel, and the stored read of its topic, record key, message, and pointer.
 * Only the first binding of a channel, or of a pointer, counts. The Core stores a read
 * only with an index, so a read of a channel that has none or no longer exists is
 * skipped. It reads the stored reads again first, so it keeps the reads that another
 * deploy stored since the form loaded.
 */
export const bind = async (
  client: Synnax,
  { key }: Pick<kafka.cluster.Cluster, "key">,
  bindings: ReadBinding[],
): Promise<void> => {
  const keys = bindings.map(({ channel }) => channel);
  const indexes = new Map(
    (keys.length === 0 ? [] : await client.channels.retrieve(keys)).map((ch) => [
      ch.key,
      ch.isIndex ? ch.key : ch.index,
    ]),
  );
  const channels = new Set<channel.Key>();
  const ids = new Set<string>();
  const wanted: kafka.cluster.Read[] = [];
  for (const { recordKey, channel, ...rest } of bindings) {
    const index = indexes.get(channel) ?? 0;
    const read: kafka.cluster.Read = {
      ...rest,
      recordKey: recordKey === "" ? undefined : recordKey,
      index,
      channel,
    };
    const id = readID(read);
    if (index === 0 || channels.has(channel) || ids.has(id)) continue;
    channels.add(channel);
    ids.add(id);
    wanted.push(read);
  }
  const { reads } = await client.kafka.clusters.retrieve({ key });
  const kept = reads.filter(
    (read) => !channels.has(read.channel) && !ids.has(readID(read)),
  );
  const next = [...kept, ...wanted];
  const same =
    next.length === reads.length &&
    next.every((read, i) => readValue(read) === readValue(reads[i]));
  if (same) return;
  await client.kafka.clusters.dispatch(
    key,
    kafka.cluster.set({ path: ["reads"], value: next }),
  );
};
