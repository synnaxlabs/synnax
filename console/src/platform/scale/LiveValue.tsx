// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/scale/LiveValue.css";

import { type channel, TimeSpan } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, LatestSample } from "@synnaxlabs/pluto";
import { curve, unit } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { digitsOf, format } from "@/platform/scale/format";

const CLASS = "live-value";

const INTERVAL = TimeSpan.milliseconds(200);

/** How the next deploy scales the raw readings. */
export interface NextScale {
  /** Absent when the value is the raw reading. */
  curve?: curve.Curve;
  /** Empty when the channel keeps its unit. */
  unit: string;
}

/**
 * @returns the value after the next deploy, if it shows as another number or in another
 * unit than held, that of the channel. A deploy keeps the tare of an input that it
 * scales as before, and clears it for a new scale.
 */
const nextValue = (
  { curve: c, unit: given }: NextScale,
  reading: number,
  value: number,
  held: string,
  tare: number,
): string | undefined => {
  const next = c == null ? reading : curve.evaluate(c, reading);
  const scaled = value + tare;
  const nextUnit = given === "" ? held : unit.normalize(given);
  // The difference of two equal values that are not finite is NaN.
  if (Object.is(next, scaled) || Math.abs(next - scaled) <= 10 ** -digitsOf(next))
    return nextUnit === held ? undefined : format(value, nextUnit);
  return format(next, nextUnit);
};

export interface LiveValueProps {
  /** Remount under a React key to change it. */
  channel: channel.Key;
  /**
   * The channel that saves the raw readings, if there is one. Remount under a React key
   * to change it.
   */
  raw?: channel.Key;
  /** Set while a deploy can change the value. */
  next?: NextScale;
  /** The offset that the task subtracts from the value. */
  tare?: number;
}

/**
 * The newest value of a channel, with its unit. Nothing until the channel has one. With
 * raw readings, it starts at the newest one, as "0.5509 V → 6.2 psi", and says what a
 * deploy makes of it.
 */
export const LiveValue = ({
  channel,
  raw,
  next,
  tare = 0,
}: LiveValueProps): ReactElement | null => {
  const sample = LatestSample.use({ channel, paired: raw, interval: INTERVAL });
  const { data: held = "" } = Channel.useResultUnit({ key: channel });
  const { data: rawUnit = "" } = Channel.useResultUnit(
    raw == null ? null : { key: raw },
  );
  if (sample == null) return null;
  const { paired } = sample;
  const value = format(sample.value, held);
  const reading = paired == null ? undefined : format(paired, rawUnit);
  const pending =
    paired == null || next == null
      ? undefined
      : nextValue(next, paired, sample.value, held, tare);
  // A reading with no unit can repeat the number of a value with one.
  const isRepeat = reading === value || reading === format(sample.value, "");
  return (
    <Flex.Box x align="center" gap="small" className={CSS.B(CLASS)}>
      {reading != null && !isRepeat && (
        <>
          <Text.Text
            el="output"
            aria-label="Raw reading now"
            variant="numeric"
            color={9}
          >
            {reading}
          </Text.Text>
          <Text.Text color={8} aria-hidden>
            →
          </Text.Text>
        </>
      )}
      <Text.Text
        el="output"
        aria-label="Value now"
        variant="numeric"
        color={11}
        weight={500}
      >
        {value}
      </Text.Text>
      {pending != null && (
        <Text.Text
          el="output"
          aria-label="Value after redeploy"
          variant="numeric"
          status="warning"
          className={CSS.BE(CLASS, "next")}
        >
          {pending} after redeploy
        </Text.Text>
      )}
    </Flex.Box>
  );
};
