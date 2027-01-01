// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Flux } from "@synnaxlabs/pluto";
import type { ClipboardEvent, ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/tcp/server/queries";
import { INTEGRATION_KEY, MAKE, SCAN_TYPE } from "@/feature/tcp/server/types";
import { Address } from "@/platform/address";
import { Device } from "@/platform/device";

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "TCP",
  initialValues: INITIAL_VALUES,
  beforeValidate,
  test: async (client, values) => await Device.testDevice(client, SCAN_TYPE, values),
});

/** The connect form of a typed TCP server. Closes with the key of the server. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  const handlePaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const pasted = Address.splitPaste(e);
    if (pasted == null) return;
    const { host, port = 0 } = pasted.address;
    result.form.set(formPath.address, { host, port });
  };
  return (
    <Device.ConnectForm
      {...result}
      icon={<Icon.Network />}
      title={TITLE}
      namePlaceholder="Device name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <Flex.Box x>
          <Form.TextField
            path={formPath.address.host}
            label="Host"
            padHelpText={false}
            required
            grow
            inputProps={{ onPaste: handlePaste }}
          />
          <Form.Field<number>
            path={formPath.address.port}
            label="Port"
            padHelpText={false}
            required
          >
            {(p) => <Address.PortInput {...p} emptyValue={0} />}
          </Form.Field>
        </Flex.Box>
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

const TITLE = "TCP device";

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "TCP",
  title: TITLE,
  description: "Read and write ICD messages on a TCP connection.",
  icon: <Icon.Network />,
  make: MAKE,
  location: { shape: "address" },
  Connect,
};
