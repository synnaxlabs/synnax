// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import {
  BAUD_RATES,
  PARITIES,
  type Parity,
  STOP_BITS,
  type Transport,
  type WriteCodes,
} from "@/feature/modbus/device/types";

export const SelectTransport = (props: Select.ButtonsProps<Transport>) => (
  <Select.Buttons<Transport> {...props}>
    <Select.Item<Transport> itemKey="tcp">
      <Icon.Network />
      TCP
    </Select.Item>
    <Select.Item<Transport> itemKey="rtu">
      <Icon.Serial />
      Serial
    </Select.Item>
  </Select.Buttons>
);

const numberItems = (values: readonly number[]): ReactElement[] =>
  values.map((v) => (
    <Select.Item<number> key={v} itemKey={v}>
      {v.toString()}
    </Select.Item>
  ));

export const BaudRateField = Form.buildSelectField<number>({
  fieldProps: { label: "Baud rate", padHelpText: false },
  inputProps: {
    resourceName: "baud rate",
    allowNone: false,
    children: numberItems(BAUD_RATES),
  },
});

const PARITY_NAMES: Record<Parity, string> = {
  none: "None",
  even: "Even",
  odd: "Odd",
};

export const ParityField = Form.buildSelectField<Parity>({
  fieldProps: { label: "Parity", padHelpText: false },
  inputProps: {
    resourceName: "parity",
    allowNone: false,
    children: PARITIES.map((parity) => (
      <Select.Item<Parity> key={parity} itemKey={parity}>
        {PARITY_NAMES[parity]}
      </Select.Item>
    )),
  },
});

export const StopBitsField = Form.buildSelectField<number>({
  fieldProps: { label: "Stop bits", padHelpText: false },
  inputProps: {
    resourceName: "stop bits",
    allowNone: false,
    children: numberItems(STOP_BITS),
  },
});

export const SelectWriteCodes = (props: Select.ButtonsProps<WriteCodes>) => (
  <Select.Buttons<WriteCodes> {...props}>
    <Select.Item<WriteCodes>
      itemKey="multiple"
      tooltip="Writes each run of adjacent addresses with FC15 or FC16"
      tooltipLocation="top"
    >
      Multiple
    </Select.Item>
    <Select.Item<WriteCodes>
      itemKey="single"
      tooltip="Writes each coil with FC05 and each register with FC06"
      tooltipLocation="top"
    >
      Single
    </Select.Item>
  </Select.Buttons>
);
