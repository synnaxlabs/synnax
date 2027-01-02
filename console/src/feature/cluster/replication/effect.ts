// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication } from "@synnaxlabs/client";
import { deep, Size, TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";

/** What a policy would change between two or more Cores, in numbers. */
export interface Effect {
  /** How many channels the policy copies. */
  channels: number;
  /** How many channels are copied now and no more after a save. */
  stopped: number;
  /** What the channels store in a second. */
  rate: Size;
  /** What the channels have stored. Zero when each is copied in this detail already. */
  saved: Size;
  /** Whether less than the rate crosses. */
  isReduced: boolean;
  /** Whether less than the saved data crosses. */
  isPart: boolean;
}

export const NONE: Effect = {
  channels: 0,
  stopped: 0,
  rate: Size.bytes(0),
  saved: Size.bytes(0),
  isReduced: false,
  isPart: false,
};

const HOUR = TimeSpan.hours(1).seconds;

/** @returns what a policy with the given samples changes on one Core that sends. */
export const effectOf = (
  { changes, stopped, size, lastHour }: replication.Preview,
  samples: replication.Samples,
): Effect => {
  let channels = 0;
  let same = 0;
  changes.forEach((change) => {
    channels += change.channels;
    if (change.samples != null && deep.equal(change.samples, samples))
      same += change.channels;
  });
  const isReduced = samples.type === "reduced";
  const isSame = same === channels;
  return {
    channels,
    stopped,
    rate: Size.bytes(lastHour.valueOf() / HOUR),
    saved: isSame ? Size.bytes(0) : size,
    isReduced,
    // The size covers all channels, also the ones that are copied already.
    isPart: !isSame && (isReduced || changes.some(({ rule }) => rule != null)),
  };
};

/** @returns what a policy changes on several Cores together. */
export const sumEffects = (effects: readonly Effect[]): Effect =>
  effects.reduce<Effect>(
    (sum, next) => ({
      channels: sum.channels + next.channels,
      stopped: sum.stopped + next.stopped,
      rate: Size.bytes(sum.rate.valueOf() + next.rate.valueOf()),
      saved: Size.bytes(sum.saved.valueOf() + next.saved.valueOf()),
      isReduced: sum.isReduced || next.isReduced,
      isPart: sum.isPart || next.isPart,
    }),
    NONE,
  );

const sizeText = (size: Size, isLimit: boolean): string => {
  // A rate is no whole number of bytes, and a part of one byte is not worth a digit.
  const text = Size.bytes(Math.round(size.valueOf())).toString("semantic");
  return isLimit ? `up to ${text}` : text;
};

/** @returns the data that comes in each second from now on. */
export const newDataText = ({ rate, isReduced }: Effect): string =>
  `${sizeText(rate, isReduced && !rate.isZero)}/s`;

/** @returns the data that is stored already and crosses once. */
export const savedDataText = ({ saved, isPart }: Effect): string =>
  saved.isZero ? "No change" : sizeText(saved, isPart);

/** @returns what stops, with the Core that keeps the samples, or null for nothing. */
export const stoppedText = ({ stopped }: Effect, there: string): string | null =>
  stopped === 0
    ? null
    : `${pluralize("channel", stopped, true)} ${stopped === 1 ? "stops" : "stop"}. ` +
      `${stopped === 1 ? "Its" : "Their"} samples stay on ${there}.`;
