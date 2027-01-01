// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import type { Flux } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/serial/port/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/serial/port/types";
import { Device } from "@/platform/device";
import { Serial } from "@/platform/serial";

const linePath = formPath.line;

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.path, get(formPath.path).value.trim());
};

const PARITY_NAMES: Record<serial.port.Parity, string> = {
  none: "None",
  even: "Even",
  odd: "Odd",
  mark: "Mark",
  space: "Space",
};

const FLOW_CONTROL_NAMES: Record<serial.port.FlowControl, string> = {
  none: "None",
  hardware: "RTS/CTS",
  software: "XON/XOFF",
};

const ParityField = Form.buildSelectField<serial.port.Parity>({
  fieldProps: { label: "Parity", padHelpText: false },
  inputProps: {
    resourceName: "parity",
    allowNone: false,
    children: serial.port.PARITYS.map((parity) => (
      <Select.Item<serial.port.Parity> key={parity} itemKey={parity}>
        {PARITY_NAMES[parity]}
      </Select.Item>
    )),
  },
});

const StopBitsField = Form.buildSelectField<serial.port.StopBits>({
  fieldProps: { label: "Stop bits", padHelpText: false },
  inputProps: {
    resourceName: "stop bits",
    allowNone: false,
    children: serial.port.STOP_BITS.map((bits) => (
      <Select.Item<serial.port.StopBits> key={bits} itemKey={bits}>
        {bits}
      </Select.Item>
    )),
  },
});

const FlowControlField = (): ReactElement => (
  <Form.Field<serial.port.FlowControl>
    path={linePath.flowControl}
    label="Flow control"
    padHelpText={false}
  >
    {({ value, onChange }) => (
      <Select.Buttons<serial.port.FlowControl> value={value} onChange={onChange}>
        {serial.port.FLOW_CONTROLS.map((flow) => (
          <Select.Item<serial.port.FlowControl> key={flow} itemKey={flow}>
            {FLOW_CONTROL_NAMES[flow]}
          </Select.Item>
        ))}
      </Select.Buttons>
    )}
  </Form.Field>
);

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "Serial",
  initialValues: INITIAL_VALUES,
  beforeValidate,
  test: async (client, values) =>
    await Device.testDevice(client, serial.SCAN_TYPE, values),
});

/** The connect form of a typed serial port. Closes with the key of the port. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      {...result}
      icon={<Icon.Serial />}
      title={TITLE}
      namePlaceholder="Device name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <Serial.PortField path={formPath.path} label="Serial port" />
      </Form.Section>
      <Form.Section title="Line">
        <Form.Pair>
          <Form.NumericField
            path={linePath.baudRate}
            label="Baud rate"
            padHelpText={false}
          />
          <Form.NumericField
            path={linePath.dataBits}
            label="Data bits"
            padHelpText={false}
          />
        </Form.Pair>
        <Form.Pair>
          <ParityField path={linePath.parity} />
          <StopBitsField path={linePath.stopBits} />
        </Form.Pair>
        <FlowControlField />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

const TITLE = "Serial device";

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "Serial",
  title: TITLE,
  description: "Read and write ICD messages on a serial port.",
  icon: <Icon.Serial />,
  make: MAKE,
  location: { shape: "plain" },
  Connect,
};
