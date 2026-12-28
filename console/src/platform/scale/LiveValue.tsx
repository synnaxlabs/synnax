// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, TimeSpan } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { LatestSample } from "@synnaxlabs/pluto";
import { notation } from "@synnaxlabs/x";
import type { ReactElement } from "react";

const INTERVAL = TimeSpan.milliseconds(200);

/** @returns the fraction digits that show a number with about four digits. */
const digitsOf = (value: number): number =>
  Math.min(4, Math.max(0, 3 - Math.floor(Math.log10(Math.abs(value)))));

export interface LiveValueProps {
  /** Remount under a React key to change it. */
  channel: channel.Key;
  /** The unit of the value, or empty when it is not sure. */
  unit: string;
}

/** The newest value of a channel, with its unit. Nothing until the channel has one. */
export const LiveValue = ({ channel, unit }: LiveValueProps): ReactElement | null => {
  const sample = LatestSample.use({ channel, interval: INTERVAL });
  if (sample == null) return null;
  const { value } = sample;
  const text = notation.stringifyNumber(value, digitsOf(value), "standard");
  return (
    <Text.Text
      el="output"
      aria-label="Value now"
      variant="numeric"
      color={11}
      weight={500}
      overflow="nowrap"
    >
      {unit === "" ? text : `${text} ${unit}`}
    </Text.Text>
  );
};
