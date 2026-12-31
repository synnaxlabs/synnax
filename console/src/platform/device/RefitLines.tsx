// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { AddressSelect } from "@/platform/device/AddressSelect";
import { ChannelLines } from "@/platform/device/ChannelLines";
import type { Refit } from "@/platform/device/createUseRefit";

export interface RefitLinesProps {
  refit: Refit;
  /** What the task form calls an address, such as "Port". */
  label: string;
  /** The name of the new model, such as "T4". */
  model: string;
}

/** Lists the channels that do not fit the new model, and what the replace changes. */
export const RefitLines = ({
  refit: { lines, effects, error },
  label,
  model,
}: RefitLinesProps): ReactElement => {
  const noun = label.toLowerCase();
  return (
    <>
      {lines.length > 0 && (
        <Flex.Box y gap="medium">
          <Text.Text weight={500}>
            {lines.length === 1
              ? `1 channel does not fit the ${model}`
              : `${lines.length} channels do not fit the ${model}`}
          </Text.Text>
          <ChannelLines>
            {lines.map(({ key, name, reason, options, noAddress, ...rest }) => (
              <Flex.Box key={key} x justify="between" align="center" gap="huge">
                <Flex.Box y gap="tiny">
                  <Text.Text>{name}</Text.Text>
                  <Text.Text level="small" color={9}>
                    {reason}
                  </Text.Text>
                </Flex.Box>
                {options.length > 0 ? (
                  <Input.Item
                    status={rest.refusal == null ? undefined : "error"}
                    helpText={rest.refusal}
                  >
                    <AddressSelect
                      label={label}
                      name={name}
                      value={rest.address}
                      onChange={rest.setAddress}
                      addresses={options}
                      allowNone
                    />
                  </Input.Item>
                ) : (
                  <Text.Text color={9}>
                    {noAddress ? `No ${noun} fits` : `No free ${noun}`}
                  </Text.Text>
                )}
              </Flex.Box>
            ))}
          </ChannelLines>
        </Flex.Box>
      )}
      {error != null && (
        <Text.Text status="error">{strings.capitalize(error)}</Text.Text>
      )}
      {effects.length > 0 && (
        <Flex.Box y gap="tiny">
          {effects.map((effect) => (
            <Text.Text key={effect} color={9}>
              {effect}
            </Text.Text>
          ))}
        </Flex.Box>
      )}
    </>
  );
};
