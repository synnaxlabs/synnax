// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, framer, TimeStamp } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Store } from "@synnaxlabs/lyra/store";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { errors, notation, type TelemValue, TimeSpan, unique } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import {
  type Entry,
  type EntryKey,
  isHeadingKey,
} from "@/feature/channel/explorer/groups";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

const INTERVAL = TimeSpan.SECOND;

// Lines that scroll past are never read.
const SETTLE = TimeSpan.milliseconds(50);

const OLD_AFTER = TimeSpan.seconds(5);

interface Sample {
  text: string;
  /** When the channel got the sample. Set once the sample is old. */
  at?: TimeStamp;
}

const { Context, useEntry } = Store.createEntries<Sample, channel.Key>(
  "ChannelExplorer.Values",
  (a, b) => a.text === b.text && a.at?.valueOf() === b.at?.valueOf(),
);

// One sample of these can be large, and none reads as text on a line.
const UNREADABLE = [DataType.BYTES, DataType.VIDEO];

/** @returns whether the Core can answer with a newest sample that a line can show. */
const hasValue = ({ virtual, calculated, dataType }: channel.Channel): boolean =>
  (!virtual || calculated) && !UNREADABLE.some((d) => d.equals(dataType));

/** @returns the fraction digits that keep a number near four digits long. */
const digitsOf = (value: number): number => {
  const size = Math.abs(value);
  if (size >= 1000) return 0;
  return size >= 10 ? 1 : 2;
};

const format = (value: TelemValue, dataType: DataType): string => {
  if (dataType.equals(DataType.TIMESTAMP))
    return new TimeStamp(value as bigint).toString("time", "local");
  if (typeof value === "number" && dataType.isFloat)
    return notation.stringifyNumber(value, digitsOf(value), "standard");
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
};

interface Read {
  keys: channel.Key[];
  calculated: boolean;
}

/**
 * @returns the reads that cover the channels. A calculation that does not compile fails
 * its whole read, so each calculated channel has a read of its own.
 */
const createReads = (channels: channel.Channel[]): Read[] => {
  const stored = channels.filter(({ calculated }) => !calculated);
  const alone = channels.filter(({ calculated }) => calculated);
  const reads = alone.map(({ key }) => ({ keys: [key], calculated: true }));
  if (stored.length === 0) return reads;
  return [{ keys: stored.map(({ key }) => key), calculated: false }, ...reads];
};

/**
 * Reads the newest sample of each channel on screen about once a second, while the tab
 * shows. The read costs the same at every sample rate.
 */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const client = Synnax.use();
  const { variant, details } = Synnax.useConnectionStatus();
  const { clockSkew } = details;
  const visible = Session.Panel.useSelectIsTabVisible();
  const { items, getItem } = List.useData<EntryKey, Entry>();
  const channels = items.flatMap(({ key }) => {
    if (isHeadingKey(key)) return [];
    const entry = getItem?.(key);
    return entry != null && "channel" in entry && hasValue(entry.channel)
      ? [entry.channel]
      : [];
  });
  // A channel that several tasks use can have several lines on screen.
  const shown = unique.by(channels, ({ key }) => key);
  const readable = new Set(
    Access.useRetrievable(shown.map(({ key }) => framer.resourceID(String(key)))).map(
      ({ key }) => key,
    ),
  );
  const [samples, setSamples] = useState<ReadonlyMap<channel.Key, Sample>>(
    () => new Map(),
  );
  // A scroll that changes no channel leaves the reads alone.
  const reads = useMemoDeepEqual(
    createReads(shown.filter(({ key }) => readable.has(String(key)))),
  );
  const live = visible && variant === "success";
  useEffect(() => {
    if (client == null || !live || reads.length === 0) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const read = async (): Promise<void> => {
      const answers = await Promise.allSettled(
        reads.map(async ({ keys }) => await client.readLatest(keys, 1)),
      );
      if (stopped) return;
      const next = new Map<channel.Key, Sample>();
      const now = TimeStamp.now();
      answers.forEach((answer, i) => {
        if (answer.status === "rejected") {
          // The line of a calculation shows why it fails.
          if (!reads[i].calculated) console.error(errors.fromUnknown(answer.reason));
          return;
        }
        answer.value.forEachUnique((key, series) => {
          const value = series.at(-1);
          const { dataType } = series;
          if (value == null || dataType == null) return;
          const at = series.timeRange.start.add(clockSkew);
          next.set(Number(key), {
            text: format(value, dataType),
            at: now.span(at).greaterThan(OLD_AFTER) ? at : undefined,
          });
        });
      });
      setSamples(next);
      timer = setTimeout(() => void read(), INTERVAL.milliseconds);
    };
    timer = setTimeout(() => void read(), SETTLE.milliseconds);
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [client, live, reads, clockSkew.valueOf()]);
  return <Context value={samples}>{children}</Context>;
};

interface ValueProps {
  channel: channel.Key;
}

/** The newest value of a channel. An old one is dim, and its tooltip gives its age. */
export const Value = ({ channel }: ValueProps): ReactElement => {
  const sample = useEntry(channel);
  const at = sample?.at;
  const text = (
    <Text.Text
      level="small"
      color={at == null ? 11 : 8}
      overflow="fade"
      className={CSS.BE("channel-explorer", "value")}
    >
      {sample?.text}
    </Text.Text>
  );
  if (at == null) return text;
  return (
    <Tooltip.Dialog location="left">
      <Text.Text level="small">
        Last sample{" "}
        <Telem.Text.TimeSpanSince el="span" level="small" format="semantic">
          {at}
        </Telem.Text.TimeSpanSince>{" "}
        ago
      </Text.Text>
      {text}
    </Tooltip.Dialog>
  );
};
