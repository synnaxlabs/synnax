// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/AddressSelect.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { DeviceAddress } from "@/platform/device/sourceConfig";

export interface AddressSelectProps {
  /** What the task form calls an address, such as "Port". */
  label: string;
  /** The name of the channel that gets the address. */
  name: string;
  value?: string;
  onChange: (address: string | undefined) => void;
  addresses: readonly DeviceAddress[];
  /** Names the channels at each address in use. */
  holders?: Record<string, string>;
  /** Names the channels at each terminal in use, whichever address they use it by. */
  terminals?: Record<string, string>;
  /** Whether the channel can have no address. */
  allowNone?: boolean;
}

/** Selects a place on a device for a channel. */
export const AddressSelect = ({
  label: noun,
  name,
  value,
  onChange,
  addresses,
  holders = {},
  terminals = {},
  allowNone,
}: AddressSelectProps): ReactElement => (
  <Select.Simple
    resourceName={noun.toLowerCase()}
    value={value}
    onChange={onChange}
    allowNone={allowNone}
    triggerProps={{
      "aria-label": `${noun} of ${name}`,
      className: CSS.B("address-select"),
      ...(allowNone === true && { placeholder: `No ${noun.toLowerCase()}` }),
    }}
  >
    {addresses.map(({ address, terminal, label = address, connector, note }) => (
      <Select.Item
        key={address}
        itemKey={address}
        label={label}
        justify="between"
        gap="large"
      >
        <Flex.Box x gap="small">
          {label}
          {terminal !== address && <Text.Text color={9}>{terminal}</Text.Text>}
        </Flex.Box>
        <Text.Text color={9} overflow="fade">
          {holders[address] ?? terminals[terminal] ?? connector ?? note}
        </Text.Text>
      </Select.Item>
    ))}
  </Select.Simple>
);
