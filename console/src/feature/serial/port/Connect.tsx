// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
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
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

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

const FlowControlField = Form.buildSelectField<serial.port.FlowControl>({
  fieldProps: { label: "Flow control", padHelpText: false },
  inputProps: {
    resourceName: "flow control",
    allowNone: false,
    children: serial.port.FLOW_CONTROLS.map((flow) => (
      <Select.Item<serial.port.FlowControl> key={flow} itemKey={flow}>
        {FLOW_CONTROL_NAMES[flow]}
      </Select.Item>
    )),
  },
});

/** The connect form of a typed serial port. Closes with the key of the port. */
export const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps): ReactElement => {
  const { capture } = Analytics.use();
  const {
    form,
    save,
    status: stat,
    variant,
  } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...INITIAL_VALUES, rack: defaultRack ?? 0 },
    beforeValidate,
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const rackKey = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "Serial",
    rack: rackKey,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Serial />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Port">
              <Flex.Box x>
                <Form.TextField
                  path={formPath.path}
                  label="Port"
                  padHelpText={false}
                  required
                  inputProps={PORT_INPUT_PROPS}
                />
                <Form.NumericField
                  path={linePath.baudRate}
                  label="Baud rate"
                  padHelpText={false}
                />
              </Flex.Box>
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Line">
              <Flex.Box x>
                <Form.NumericField
                  path={linePath.dataBits}
                  label="Data bits"
                  padHelpText={false}
                />
                <ParityField path={linePath.parity} />
              </Flex.Box>
              <Flex.Box x>
                <StopBitsField path={linePath.stopBits} />
                <FlowControlField path={linePath.flowControl} />
              </Flex.Box>
            </Form.Section>
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <PlatformDevice.ConnectFooter
        reason={reason}
        variant={variant}
        message={stat.description}
        onConnect={() => save()}
        onCancel={() => close()}
        onBack={onBack}
      />
    </PlatformDevice.ConnectFrame>
  );
};

export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

const HEADER = ["Device", "Connect", "Serial device"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Device name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

const PORT_INPUT_PROPS = { placeholder: "/dev/ttyUSB0" } as const;

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "Serial",
  title: "Serial device",
  description: "Read and write ICD messages on a serial port.",
  icon: <Icon.Serial />,
  make: MAKE,
  location: { shape: "plain" },
  Connect,
};
