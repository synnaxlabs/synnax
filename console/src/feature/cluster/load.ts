// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { framer, metrics } from "@synnaxlabs/client";
import { TimeSpan } from "@synnaxlabs/x";

/** What a ring of a Core shows. */
export type Metric = "disk" | "memory" | "cpu";

/** The parts of a ring, from 0 to 1. */
export interface Share {
  now: number;
  /** What comes to it in the next 24 hours. */
  next: number;
}

const clamp = (value: number): number => Math.max(0, Math.min(1, value));

const roomOf = ({ free, reserve }: framer.DiskSpace): number =>
  Math.max(0, free.valueOf() - reserve.valueOf());

const diskOf = ({ disk, filling }: metrics.Load): Share | undefined => {
  const size = disk?.size.valueOf() ?? 0;
  if (disk == null || size <= 0) return undefined;
  // The Core stops saving before the disk is full, so no more than its room comes in.
  const next = Math.min(roomOf(disk), filling?.valueOf() ?? 0);
  return { now: clamp(1 - disk.free.valueOf() / size), next: clamp(next / size) };
};

/** @returns how full each ring of a Core is. */
export const sharesOf = (load: metrics.Load): Partial<Record<Metric, Share>> => ({
  disk: diskOf(load),
  memory: { now: clamp(load.memory / 100), next: 0 },
  cpu: { now: clamp(load.cpu / 100), next: 0 },
});

/** @returns a part from 0 to 1 in words. */
export const percentText = (part: number): string => `${Math.round(part * 100)}%`;

/** A shift is 8 hours, so a disk that lasts less needs a person now. */
const SHIFT_HOURS = 8;
/** A weekend is 3 days, so a disk that lasts longer is no problem yet. */
const WEEKEND_HOURS = 72;

export interface DiskNote {
  text: string;
  /** The same in a circle with no room for the whole text. */
  short: string;
  variant: "warning" | "error";
}

/** Minutes say more than hours up to here. */
const MAX_MINUTES = 90;

const leftText = (left: TimeSpan): string =>
  left.minutes < MAX_MINUTES
    ? `${Math.max(1, Math.round(left.minutes))} min`
    : `${Math.round(left.hours)} h`;

/** @returns when the disk of a Core is full, or null while nobody must act on it. */
export const diskNoteOf = ({ disk, filling }: metrics.Load): DiskNote | null => {
  if (disk == null) return null;
  const room = roomOf(disk);
  if (room === 0) return { text: "Disk full", short: "Disk full", variant: "error" };
  const rate = filling?.valueOf() ?? 0;
  if (rate <= 0) return null;
  const left = TimeSpan.days(room / rate);
  // The color goes by the number that a person reads, so one text has one color.
  const hours = Math.round(left.hours);
  if (hours > WEEKEND_HOURS) return null;
  const text = leftText(left);
  return {
    text: `Disk full in ${text}`,
    short: `Full in ${text}`,
    variant: hours > SHIFT_HOURS ? "warning" : "error",
  };
};
