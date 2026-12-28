// Copyright 2026 Synnax Labs, Inc.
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
import { LatestSample } from "@synnaxlabs/pluto";
import { curve, notation } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

const CLASS = "live-value";

const INTERVAL = TimeSpan.milliseconds(200);

/** @returns the fraction digits that show a number with about four digits. */
const digitsOf = (value: number): number =>
  Math.min(4, Math.max(0, 3 - Math.floor(Math.log10(Math.abs(value)))));

const format = (value: number, unit: string): string => {
  const text = notation.stringifyNumber(value, digitsOf(value), "standard");
  return unit === "" ? text : `${text} ${unit}`;
};

/** How the next deploy scales the readings. */
export interface NextScale {
  /** Absent when the value is the reading. */
  curve?: curve.Curve;
  unit: string;
}

/** @returns the value after the next deploy, if it shows as another number. */
const nextValue = (
  { curve: c, unit }: NextScale,
  reading: number,
  value: number,
): string | undefined => {
  const next = c == null ? reading : curve.evaluate(c, reading);
  // The difference of two equal values that are not finite is NaN.
  if (Object.is(next, value) || Math.abs(next - value) <= 10 ** -digitsOf(next))
    return undefined;
  return format(next, unit);
};

export interface LiveValueProps {
  /** Remount under a React key to change it. */
  channel: channel.Key;
  /**
   * The channel that saves the raw readings, if there is one. Remount under a React key
   * to change it.
   */
  raw?: channel.Key;
  /** The unit of the value, or empty when it is not sure. */
  unit: string;
  /** The unit of the raw reading, or empty when it is not sure. */
  rawUnit?: string;
  /** Set while a deploy can change the value. */
  next?: NextScale;
}

/**
 * The newest value of a channel, with its unit. Nothing until the channel has one. With
 * raw readings, it starts at the reading, as "0.5509 V → 6.2 psi", and says what a
 * deploy makes of the same reading.
 */
export const LiveValue = ({
  channel,
  raw,
  unit,
  rawUnit = "",
  next,
}: LiveValueProps): ReactElement | null => {
  const sample = LatestSample.use({ channel, paired: raw, interval: INTERVAL });
  if (sample == null) return null;
  const { paired } = sample;
  const value = format(sample.value, unit);
  const reading = paired == null ? undefined : format(paired, rawUnit);
  const pending =
    paired == null || next == null ? undefined : nextValue(next, paired, sample.value);
  return (
    <Flex.Box x align="center" gap="small" className={CSS.B(CLASS)}>
      {reading != null && reading !== value && (
        <>
          <Text.Text el="output" aria-label="Reading now" variant="numeric" color={9}>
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
