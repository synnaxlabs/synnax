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
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/tcp/server/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/tcp/server/types";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

/** The connect form of a typed TCP server. Closes with the key of the server. */
const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps): ReactElement => {
  const { capture } = Analytics.use();
  const result = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...INITIAL_VALUES, rack: defaultRack ?? 0 },
    beforeValidate,
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const rackKey = Form.useFieldValue(formPath.rack, { ctx: result.form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "TCP",
    rack: rackKey,
  });
  return (
    <PlatformDevice.ConnectForm
      {...result}
      icon={<Icon.Network />}
      header={HEADER}
      namePlaceholder="Device name"
      reason={reason}
      onCancel={() => close()}
      onBack={onBack}
    >
      <Form.Section title="Server">
        <Flex.Box x>
          <Form.TextField
            path={formPath.address.host}
            label="Host"
            padHelpText={false}
            required
            grow
            inputProps={HOST_INPUT_PROPS}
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
        <PlatformDevice.RackField integration={INTEGRATION_KEY} />
      </Form.Section>
    </PlatformDevice.ConnectForm>
  );
};

export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

const HEADER = ["Device", "Connect", "TCP device"];

const HOST_INPUT_PROPS = { placeholder: "192.168.1.20" } as const;

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "TCP",
  title: "TCP device",
  description: "Read and write ICD messages on a TCP connection.",
  icon: <Icon.Network />,
  make: MAKE,
  location: { shape: "address" },
  Connect,
};
