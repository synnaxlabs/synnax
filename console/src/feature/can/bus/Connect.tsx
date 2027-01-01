// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { BACKEND_NAMES } from "@/feature/can/bus/adapter";
import { INTERFACE_PATH, InterfaceField } from "@/feature/can/bus/InterfaceField";
import {
  EMPTY_ADAPTERS,
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/can/bus/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/can/bus/types";
import { Device } from "@/platform/device";

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  const adapter = get(formPath.adapter).value;
  if (adapter.backend === "socketcan") set(INTERFACE_PATH, adapter.interface.trim());
};

const BackendField = (): ReactElement => {
  const { set } = Form.useContext();
  const value = Form.useFieldValue(formPath.adapter.backend);
  const handleChange = (backend: can.bus.Backend) =>
    set(formPath.adapter, EMPTY_ADAPTERS[backend]);
  return (
    <Input.Item label="Backend" padHelpText={false}>
      <Form.Halves>
        <Select.Simple<can.bus.Backend>
          value={value}
          onChange={handleChange}
          resourceName="backend"
          allowNone={false}
        >
          {can.bus.BACKENDS.map((backend) => (
            <Select.Item<can.bus.Backend> key={backend} itemKey={backend}>
              {BACKEND_NAMES[backend]}
            </Select.Item>
          ))}
        </Select.Simple>
      </Form.Halves>
    </Input.Item>
  );
};

const FD = can.bus.fdZ.parse({});

/** The CAN FD checkbox, and the bitrate of the data phase while it is on. */
const FDFields = (): ReactElement => {
  const { set } = Form.useContext();
  const fd = Form.useFieldValue(formPath.fd, { optional: true });
  return (
    <Form.Pair>
      <Input.Item label="CAN FD" padHelpText={false}>
        <Input.Checkbox
          value={fd != null}
          onChange={(on) => set(formPath.fd, on ? FD : undefined)}
        />
      </Input.Item>
      {fd != null && (
        <Form.NumericField
          path={deep.present(formPath.fd).dataBitrate}
          label="Data bitrate"
          padHelpText={false}
          inputProps={BITRATE_INPUT_PROPS}
        />
      )}
    </Form.Pair>
  );
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "CAN",
  initialValues: INITIAL_VALUES,
  beforeValidate,
  test: async (client, values) =>
    await Device.testDevice(client, can.SCAN_TYPE, values),
});

/** The connect form of a typed CAN bus. Closes with the key of the bus. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      {...result}
      icon={<Icon.CAN />}
      title={TITLE}
      namePlaceholder="Bus name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <BackendField />
        <InterfaceField blocked={result.reason} />
      </Form.Section>
      <Form.Section title="Bus">
        <Form.NumericField
          path={formPath.bitrate}
          label="Bitrate"
          padHelpText={false}
          inputProps={BITRATE_INPUT_PROPS}
        />
        <FDFields />
        <Form.CheckboxField
          path={formPath.listenOnly}
          label="Listen only"
          padHelpText={false}
        />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

const TITLE = "CAN bus";

const BITRATE_INPUT_PROPS = { endContent: "bit/s" } as const;

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "CAN",
  title: TITLE,
  description: "Read and write ICD messages on a CAN bus.",
  icon: <Icon.CAN />,
  make: MAKE,
  location: { shape: "plain" },
  Connect,
};
