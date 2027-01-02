// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/Readouts.css";

import { type channel, DataType, framer, TimeStamp } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Store } from "@synnaxlabs/lyra/store";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Synnax } from "@synnaxlabs/pluto";
import {
  type destructor,
  errors,
  notation,
  type TelemValue,
  TimeSpan,
} from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";

const B = "channel-readout";

const INTERVAL = TimeSpan.SECOND;

// Lines that scroll past are never read.
const SETTLE = TimeSpan.milliseconds(50);

const OLD_AFTER = TimeSpan.seconds(5);

interface Sample {
  text: string;
  /** When the channel got the sample. Set once the sample is old. */
  at?: TimeStamp;
}

// Null for a channel that has no samples. A channel with no entry has no answer yet.
const { Context, useEntry } = Store.createEntries<Sample | null, channel.Key>(
  "Channel.Readouts",
  (a, b) => a?.text === b?.text && a?.at?.valueOf() === b?.at?.valueOf(),
);

interface Line {
  key: channel.Key;
  calculated: boolean;
}

/** The lines on screen that show a readout. */
class Lines {
  private readonly lines = new Set<Line>();
  private readonly listeners = new Set<() => void>();

  /** Adds a line until the returned function removes it. */
  readonly add = (line: Line): destructor.Destructor => {
    const shown = this.get().some(({ key }) => key === line.key);
    this.lines.add(line);
    if (!shown) for (const listener of this.listeners) listener();
    return () => this.lines.delete(line);
  };

  /** Calls the listener each time a channel that had no line gets one. */
  onAdd(listener: () => void): destructor.Destructor {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  /** Returns the channels of the lines. One channel can have several lines. */
  get(): Line[] {
    return [...new Map([...this.lines].map((line) => [line.key, line])).values()];
  }
}

const [LinesContext, useLines] = context.create<Pick<Lines, "add">>({
  displayName: "Channel.LinesContext",
  providerName: "Channel.Readouts",
});

// One sample of these can be large, and none reads as text on a line.
const UNREADABLE = [DataType.BYTES, DataType.VIDEO];

type Readable = Pick<channel.Channel, "key" | "virtual" | "calculated" | "dataType">;

/** @returns whether the Core can answer with a newest sample that a line can show. */
const hasValue = ({ virtual, calculated, dataType }: Readable): boolean =>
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
 * @returns the reads that cover the lines. A calculation that does not compile fails
 * its whole read, so each calculated channel has a read of its own.
 */
const createReads = (lines: Line[]): Read[] => {
  const stored = lines.filter(({ calculated }) => !calculated);
  const alone = lines.filter(({ calculated }) => calculated);
  const reads = alone.map(({ key }) => ({ keys: [key], calculated: true }));
  if (stored.length === 0) return reads;
  return [{ keys: stored.map(({ key }) => key), calculated: false }, ...reads];
};

export interface ReadoutsProps extends PropsWithChildren {
  /** Whether the user can see the surface. A hidden one reads nothing. */
  visible: boolean;
}

/**
 * Reads the newest sample of each channel that has a {@link Readout} on screen, about
 * once a second. The read costs the same at every sample rate.
 */
export const Readouts = ({ visible, children }: ReadoutsProps): ReactElement => {
  const client = Synnax.use();
  const { variant, details } = Synnax.useConnectionStatus();
  const { clockSkew } = details;
  const [lines] = useState(() => new Lines());
  const [samples, setSamples] = useState<ReadonlyMap<channel.Key, Sample | null>>(
    () => new Map(),
  );
  const live = visible && variant === "success";
  useEffect(() => {
    if (client == null || !live) return;
    // The newest read. A line that shows while a read is in flight starts another.
    let turn = 0;
    let timer: ReturnType<typeof setTimeout>;
    const read = async (own: number): Promise<void> => {
      const reads = createReads(lines.get());
      if (reads.length === 0) return;
      const answers = await Promise.allSettled(
        reads.map(async ({ keys }) => await client.readLatest(keys, 1)),
      );
      if (own !== turn) return;
      const next = new Map<channel.Key, Sample | null>();
      const now = TimeStamp.now();
      for (const [i, answer] of answers.entries()) {
        if (answer.status === "rejected") {
          // The line of a calculation shows why it fails.
          if (!reads[i].calculated) console.error(errors.fromUnknown(answer.reason));
          continue;
        }
        for (const key of reads[i].keys) next.set(key, null);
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
      }
      setSamples(next);
      schedule(INTERVAL);
    };
    const schedule = (after: TimeSpan): void => {
      clearTimeout(timer);
      turn += 1;
      const own = turn;
      timer = setTimeout(() => void read(own), after.milliseconds);
    };
    const stop = lines.onAdd(() => schedule(SETTLE));
    schedule(SETTLE);
    return () => {
      stop();
      turn += 1;
      clearTimeout(timer);
    };
  }, [client, live, lines, clockSkew.valueOf()]);
  return (
    <LinesContext value={lines}>
      <Context value={samples}>{children}</Context>
    </LinesContext>
  );
};

export interface ReadoutProps {
  channel: Readable;
  /** The color of a fresh value. An old one is dimmer. */
  color?: Text.TextProps["color"];
  className?: string;
}

/**
 * The newest value of a channel, which {@link Readouts} above it reads. An old one is
 * dim, and its tooltip gives its age.
 */
export const Readout = ({
  channel: ch,
  color = 11,
  className,
}: ReadoutProps): ReactElement => {
  const { key, calculated } = ch;
  const { add } = useLines("Channel.Readout");
  const granted = Access.useRetrieveGranted(framer.resourceID(String(key)));
  const readable = granted && hasValue(ch);
  useEffect(
    () => (readable ? add({ key, calculated }) : undefined),
    [add, readable, key, calculated],
  );
  const sample = useEntry(key);
  const at = sample?.at;
  const isEmpty = sample === null || !hasValue(ch);
  const text = (
    <Text.Text
      level="small"
      color={at == null ? color : 8}
      overflow="fade"
      className={CSS.cls(CSS.B(B), isEmpty && CSS.BM(B, "empty"), className)}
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
