// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { type Size, TimeSpan, type TimeStamp } from "@synnaxlabs/x";

import { describeFailure } from "@/core/change";
import { isMoving } from "@/core/move";
import type { Snapshot } from "@/core/snapshot";

/**
 * @returns whether the move brings the data of an older Core, so the Core never used
 * the folder that it comes from.
 */
export const isOlder = (move: installation.Move): boolean => move.older;

/** @returns whether an administrator canceled the copy of the data of an older Core. */
export const isCopyCanceled = (move: installation.Move): boolean =>
  isOlder(move) && move.phase === "failed" && move.error == null;

/** @returns that the move, or the copy of older data, failed, in one line. */
export const describeMoveFailure = (move: installation.Move): string =>
  describeFailure(
    isOlder(move)
      ? { type: "use_data", path: move.from, stop: false }
      : { type: "move" },
  );

/**
 * @returns whether the Core has the data of an older one, with the password that each
 * Core up to 0.62 started with. The person can keep it.
 */
export const isPasswordShared = ({ state }: Snapshot): boolean =>
  state?.setup?.shared === true;

/** @returns whether nobody uses the Core yet, also while it cannot start. */
export const isNew = (snapshot: Snapshot): boolean =>
  snapshot.state?.setup != null && !isPasswordShared(snapshot);

/**
 * @returns whether to offer the data of an older Core before the first setup. An older
 * Core that runs often holds the port of the new one.
 */
export const offersOlder = (snapshot: Snapshot): boolean => {
  const { condition, state, move } = snapshot;
  // The state can be a moment behind the copy that ended the setup.
  if (move?.phase === "done" && isOlder(move)) return false;
  const blocked = condition === "failed" && state?.cause?.type === "port_in_use";
  return isNew(snapshot) && !isMoving(snapshot) && (condition === "running" || blocked);
};

/** @returns whether the Core only waits for the data of an older one. */
export const awaitsOlder = (snapshot: Snapshot): boolean => {
  const { condition, move } = snapshot;
  if (move == null || !isOlder(move) || !isMoving(snapshot)) return false;
  return condition === "moving" || isNew(snapshot);
};

/**
 * @returns what a copy of the data needs, when the disk of the Core has less. Null when
 * it has room, or when nobody knows.
 */
export const findShortage = (
  { size }: installation.OlderData,
  { state }: Snapshot,
): Size | null => {
  if (size == null || state?.disk == null) return null;
  const { free, reserve } = state.disk;
  const needed = size.add(reserve);
  return needed.valueOf() > free.valueOf() ? needed : null;
};

/**
 * @returns whether only this computer can connect once the Core uses the data. Without
 * the settings of the older Core, this one keeps its own.
 */
export const staysLocal = (
  { listen }: installation.OlderData,
  { state }: Snapshot,
): boolean =>
  listen == null && (state?.settings?.listener?.networks ?? "none") === "none";

/** Writes the home folder of the person as `~`. Windows has no such short name. */
export const shortenPath = (path: string, home: string | null): string => {
  if (!home?.startsWith("/")) return path;
  return path === home || path.startsWith(`${home}/`)
    ? `~${path.slice(home.length)}`
    : path;
};

const formatDay = (time: TimeStamp, now: TimeStamp): string => {
  if (time.isSameDay(now, "local")) return "today";
  if (time.isSameDay(now.sub(TimeSpan.DAY), "local")) return "yesterday";
  const day = time.toString("date", "local");
  const year = time.date().getFullYear();
  return year === now.date().getFullYear() ? day : `${day}, ${year}`;
};

/** @returns how large the data is and when a Core last used it, in one line. */
export const describeUse = (
  { size, written }: installation.OlderData,
  now: TimeStamp,
): string => {
  const used = `used ${formatDay(written, now)}`;
  return size == null ? `Last ${used}` : `${size.toString("semantic")}, last ${used}`;
};
