// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

export interface UnitUsesProps {
  /** The units that the numbers of a program are in. */
  uses: channel.UnitUse[];
  /** Takes the numbers for a channel to be in the unit of the channel. */
  onFollow: (key: channel.Key) => void;
  disabled?: boolean;
  className?: string;
}

const describe = (name: string, used: string, unit: string): string => {
  const numbers = used === "" ? "have no unit" : `are in ${used}`;
  const now = unit === "" ? "has no unit" : `is in ${unit}`;
  return `Numbers for ${name} ${numbers}. The channel ${now} now.`;
};

const Uses = ({
  uses,
  onFollow,
  disabled,
  className,
}: UnitUsesProps): ReactElement | null => {
  const { data } = Channel.useResultMultiple({
    where: { key: { in: uses.map((u) => u.channel) } },
  });
  const earlier = uses.flatMap(({ channel: key, unit }) => {
    const ch = data?.find((c) => c.key === key);
    if (ch == null) return [];
    const used = ch.units?.[unit] ?? "";
    return used === ch.unit ? [] : [{ ch, used }];
  });
  if (earlier.length === 0) return null;
  return (
    <Flex.Box y gap="small" className={className}>
      {earlier.map(({ ch: { key, name, unit }, used }) => (
        <Flex.Box key={key} x align="center" justify="between">
          <Text.Text level="small" color={9}>
            {describe(name, used, unit)}
          </Text.Text>
          <Button.Button
            size="small"
            disabled={disabled}
            onClick={() => onFollow(key)}
            tooltip={
              unit === ""
                ? "Read and write the stored numbers"
                : `A number with no unit then means ${unit}`
            }
          >
            {unit === "" ? "Use no unit" : `Use ${unit}`}
          </Button.Button>
        </Flex.Box>
      ))}
    </Flex.Box>
  );
};

/**
 * A line for each channel whose numbers in a program are in another unit than the
 * channel is now, with a button that takes them to be in the unit of the channel.
 */
export const UnitUses = (props: UnitUsesProps): ReactElement | null =>
  props.uses.length === 0 ? null : <Uses {...props} />;
