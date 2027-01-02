// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { framer } from "@synnaxlabs/client";
import { type Size, TimeSpan } from "@synnaxlabs/x";

/** How much of its computer a Core uses. */
export interface Load {
  /** From 0 to 100. */
  cpu: number;
  /** From 0 to 100. */
  memory: number;
  /** Absent for a Core that keeps its samples in memory. */
  disk?: framer.DiskSpace;
  /** What the disk takes in 24 hours. Absent while the Core does not know it yet. */
  filling?: Size;
  /** The samples that the Core stores in a second. */
  recording: Size;
}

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

const diskOf = ({ disk, filling }: Load): Share | undefined => {
  const size = disk?.size.valueOf() ?? 0;
  if (disk == null || size <= 0) return undefined;
  // The Core stops saving before the disk is full, so no more than its room comes in.
  const next = Math.min(roomOf(disk), filling?.valueOf() ?? 0);
  return { now: clamp(1 - disk.free.valueOf() / size), next: clamp(next / size) };
};

/** @returns how full each ring of a Core is. */
export const sharesOf = (load: Load): Partial<Record<Metric, Share>> => ({
  disk: diskOf(load),
  memory: { now: clamp(load.memory / 100), next: 0 },
  cpu: { now: clamp(load.cpu / 100), next: 0 },
});

/** A shift is 8 hours, so a disk that lasts less needs a person now. */
const SHIFT = TimeSpan.hours(8);
/** A weekend is 3 days, so a disk that lasts longer is no problem yet. */
const WEEKEND = TimeSpan.days(3);

export interface DiskNote {
  text: string;
  variant: "warning" | "error";
}

const leftText = (left: TimeSpan): string => {
  if (left.valueOf() < TimeSpan.minutes(90).valueOf())
    return `${Math.max(1, Math.round(left.minutes))} min`;
  return `${Math.round(left.hours)} h`;
};

/** @returns when the disk of a Core is full, or null while nobody must act on it. */
export const diskNoteOf = ({ disk, filling }: Load): DiskNote | null => {
  if (disk == null) return null;
  const room = roomOf(disk);
  if (room === 0) return { text: "Disk full", variant: "error" };
  const rate = filling?.valueOf() ?? 0;
  const days = room / rate;
  if (rate <= 0 || days > WEEKEND.days) return null;
  const left = TimeSpan.days(days);
  return {
    text: `Disk full in ${leftText(left)}`,
    variant: left.valueOf() > SHIFT.valueOf() ? "warning" : "error",
  };
};
