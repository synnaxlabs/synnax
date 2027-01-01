// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { options } from "@/unit/options";
import { Select } from "@/unit/Select";
import { change, type Settings } from "@/unit/settings";

/** Props for {@link Field}. */
export interface FieldProps<S extends Settings> {
  /** The channel that the numbers are of, or 0 for none. */
  channel: channel.Key;
  /** The config that holds the unit and the numbers in it. */
  settings: S;
  /** Called with the settings in another unit, each number at the same quantity. */
  onChange: (settings: S) => void;
  /** Whether to leave the field out when neither the channel nor the config has a unit. */
  optional?: boolean;
}

/**
 * The form field of a unit: a list of units when the numbers can convert, and otherwise
 * free text that shows after them.
 */
export const Field = <S extends Settings>({
  channel: key,
  settings,
  onChange,
  optional = false,
}: FieldProps<S>): ReactElement | null => {
  const { data: recorded = "" } = Channel.useResultUnit(
    primitive.isZero(key) ? null : { key },
  );
  const { units = "" } = settings;
  const handleChange = (next: string): void =>
    onChange(change(settings, recorded, next));
  const sources = [recorded];
  if (optional && units === "" && recorded === "") return null;
  return (
    <Input.Item label="Units" padHelpText={false}>
      {options(sources).length === 0 ? (
        <Input.Text value={units} placeholder={recorded} onChange={handleChange} />
      ) : (
        <Select
          value={units}
          sources={sources}
          auto={recorded}
          onChange={handleChange}
        />
      )}
    </Input.Item>
  );
};
