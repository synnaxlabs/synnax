// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, TimeRange, TimeStamp } from "@synnaxlabs/client";
import * as z from "zod";

import { formatZ } from "@/log/aether/format";
import { searchZ } from "@/log/aether/search";
import { telem } from "@/telem/aether";

export interface LogEntry {
  channelKey: channel.Key;
  timestamp: TimeStamp;
  value: string;
  // True when this entry was produced by splitting a sample on \n;
  continuation?: boolean;
  // The alignment of the sample, which tells apart samples that share a time.
  alignment?: bigint;
}

const filterZ = z.object({
  /** Keeps only the lines that match, when set. */
  search: searchZ.nullable().default(null),
  /** The format of each channel, which a search matches against. */
  formats: z.record(z.string(), formatZ).default({}),
});

/** Which entries a log holds. An entry the filter rejects takes no space. */
export interface Filter extends z.infer<typeof filterZ> {}

export const ZERO_FILTER: Filter = filterZ.parse({});

export interface LogSource extends telem.Source<LogEntry[]> {
  setChannels?: (channels: channel.Key[]) => void;
  /** Reads the entries again with the filter, from the newest samples. */
  setFilter?: (filter: Filter) => void;
  /** Reads entries older than the oldest one, if the channels store any. */
  loadOlder?: () => void;
  /** Reads entries newer than the newest one, when the source is not live. */
  loadNewer?: () => void;
  /** The times the channels store, or null until the oldest is known. */
  readonly timeRange?: TimeRange | null;
  /** Whether the entries hold the oldest stored sample of each channel. A source
   * without it holds all it has. */
  readonly exhausted?: boolean;
  /**
   * The oldest time the reads of every channel reached. Null before any read, or once
   * the reads hold the oldest stored sample of each channel.
   */
  readonly reached?: TimeStamp | null;
  /**
   * Whether the last page read kept no lines under the filter. The log then reads the
   * next page only when a scroll asks for it.
   */
  readonly stalled?: boolean;
  /** Whether the entries end at the newest samples. A source without it is live. */
  readonly live?: boolean;
  /** Moves a source that is not live back to the newest samples. */
  resume?: () => void;
  /** The count of lines streamed in after the first read of their channel. */
  readonly streamedLines?: number;
}

export const logSourceSpecZ = telem.sourceSpecZ.extend({ valueType: z.literal("log") });
export type LogSourceSpec = z.infer<typeof logSourceSpecZ>;
