// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/ethercat/task/ChannelUsage.css";

import { type ethercat, query } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, License } from "@synnaxlabs/pluto";
import { type deep, math, primitive, strings, unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { hasIndex, indexName } from "@/feature/ethercat/task/configure";
import {
  type Channel as TaskChannel,
  type DataTypes,
  deployedReadChannelName,
  entryAt,
  hasEntry,
  mappedChannels,
  NO_TAKE_BACK,
  type PDOType,
  readChannelOf,
  type TakeBack,
  writeChannelNames,
  writeChannelOf,
} from "@/feature/ethercat/task/types";
import { CSS } from "@/platform/css";

/** @returns the keys of the channels that the slaves map. */
const mappedKeys = (slaves: ethercat.slave.Slave[]): number[] =>
  unique.unique(slaves.flatMap(mappedChannels));

/** A channel that a Start creates when no channel holds its name. */
interface Creation {
  name: string;
  /** How many data channels the Start creates for it. */
  data: number;
  /** How many index channels the Start creates for it. */
  indexes: number;
  /**
   * For the index of a slave: the default names of the channels on it. The Start takes
   * back the index of an old channel that holds one of them, and creates the index
   * otherwise, even when a channel holds its name.
   */
  joins?: string[];
}

/**
 * @param existing - The data types of the mapped channels that exist.
 * @param indexed - The keys of the mapped channels that exist and have an index.
 * @returns the channels a Start creates before it reuses names: each channel an enabled
 * channel needs that the slave does not map, and the index of a slave whose new read or
 * state channels have no index to join.
 */
const creationsOf = (
  pdoType: PDOType,
  slaves: ethercat.slave.Slave[],
  channels: TaskChannel[],
  existing: DataTypes,
  indexed: ReadonlySet<number>,
  takeBack: TakeBack,
): Creation[] =>
  slaves.flatMap((slave) => {
    const gone = (key: number) => !existing.has(key);
    const creations: Creation[] = [];
    // The read or state channels that the Start creates on the index of the slave.
    let onIndex = 0;
    const joins: string[] = [];
    for (const ch of channels) {
      if (ch.device !== slave.key || ch.disabled || !hasEntry(ch)) continue;
      if (entryAt(slave.pdos[pdoType], ch) == null) continue;
      if ("calibrated" in ch) {
        if (gone(readChannelOf(slave, ch, existing))) {
          const name = deployedReadChannelName(slave, ch, existing, takeBack);
          creations.push({ name, data: 1, indexes: 0 });
          if (primitive.isZero(ch.name)) joins.push(name);
          onIndex++;
        }
        continue;
      }
      const { cmd, state } = writeChannelNames(slave, ch);
      // A new command channel gets an index of its own.
      if (gone(writeChannelOf(slave, ch, "command")))
        creations.push({ name: cmd, data: 1, indexes: 1 });
      if (gone(writeChannelOf(slave, ch, "state"))) {
        creations.push({ name: state, data: 1, indexes: 0 });
        if (primitive.isZero(ch.stateChannelName)) joins.push(state);
        onIndex++;
      }
    }
    if (onIndex > 0 && !hasIndex(slave, pdoType, indexed))
      creations.unshift({
        name: indexName(slave, pdoType),
        data: 0,
        indexes: 1,
        joins,
      });
    return creations;
  });

const createsText = (data: number, indexes: number): string => {
  const parts: string[] = [];
  if (data > 0) parts.push(strings.count(data, "channel"));
  if (indexes > 0) parts.push(strings.count(indexes, "time channel"));
  return parts.length === 0 ? "no channels" : parts.join(" and ");
};

export interface ChannelUsageProps {
  pdoType: PDOType;
  /** The path of the channels of the task in the form. */
  path: deep.Target<TaskChannel[]>;
  /** The slaves that the channels use, or undefined while they load. */
  slaves: ethercat.slave.Slave[] | undefined;
  /** Whether the query for the slaves failed. */
  slavesFailed: boolean;
  /**
   * The channels that a deploy of read channels takes back, or null while they load. A
   * write task leaves it out.
   */
  takeBack?: TakeBack | null;
}

/**
 * Says how many channels a Start creates and how many of the channels that the license
 * allows are in use. Holds an empty line while the counts load, so the form above it
 * keeps its size when they arrive. Renders nothing for a task whose channels use no
 * slave, or when a query fails.
 */
export const ChannelUsage = ({
  pdoType,
  path,
  slaves,
  slavesFailed,
  takeBack = NO_TAKE_BACK,
}: ChannelUsageProps): ReactElement | null => {
  const channels = Form.useFieldValue(path);
  const keys = mappedKeys(slaves ?? []);
  const { data: mapped, variant: mappedVariant } = Channel.useResultMultiple(
    keys.length === 0 ? null : query.keysRequest(keys),
  );
  const existing: DataTypes | undefined =
    keys.length > 0 && mapped == null
      ? undefined
      : new Map((mapped ?? []).map((c) => [c.key, c.dataType.toString()]));
  const indexed = new Set(
    (mapped ?? []).filter((c) => primitive.isNonZero(c.index)).map(({ key }) => key),
  );
  const creations =
    slaves == null || existing == null || takeBack == null
      ? undefined
      : creationsOf(pdoType, slaves, channels, existing, indexed, takeBack);
  const names = unique.unique((creations ?? []).map(({ name }) => name));
  const { data: named, variant: namedVariant } = Channel.useResultMultiple(
    names.length === 0 ? null : { where: { name: { in: names } } },
  );
  const count = Channel.useResultCountLimited();
  const license = License.useResult({});
  // Without a slave to read, or after a failed query, no counts arrive.
  const noSlaves = channels.every((ch) => primitive.isZero(ch.device));
  const failed = slavesFailed || mappedVariant === "error" || namedVariant === "error";
  if (noSlaves || failed) return null;
  const className = CSS.BE("ethercat-channel-usage", "text");
  const empty = <Text.Text level="small" className={className} />;
  if (creations == null || (names.length > 0 && named == null)) return empty;
  if (license.variant === "loading") return empty;
  const inUse = count.data;
  // A count that fails, as for a user who cannot retrieve channels, leaves it out.
  if (inUse == null && count.variant !== "error") return empty;
  const held = new Set((named ?? []).map(({ name }) => name));
  const created = creations.filter(({ name, joins }) =>
    joins == null ? !held.has(name) : !joins.some((n) => held.has(n)),
  );
  const data = math.sum(created.map((c) => c.data));
  const indexes = math.sum(created.map((c) => c.indexes));
  const cap = license.data?.license?.channels ?? 0;
  let message = `Start creates ${createsText(data, indexes)}`;
  if (inUse == null) message += ".";
  else if (cap === 0) message += `, ${strings.count(inUse, "channel")} in use.`;
  else message += `, ${inUse} of ${strings.count(cap, "channel")} in use.`;
  const over = cap === 0 || inUse == null ? 0 : inUse + data + indexes - cap;
  if (over > 0)
    message += ` Delete ${strings.count(over, "channel")} before you start the task.`;
  return (
    <Text.Text
      level="small"
      color={over > 0 ? undefined : 9}
      status={over > 0 ? "warning" : undefined}
      className={className}
    >
      {message}
    </Text.Text>
  );
};
