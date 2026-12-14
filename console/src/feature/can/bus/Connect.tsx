// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/can/bus/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/can/bus/types";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const INTERFACE_PATH = deep.variant(formPath.adapter, "backend", "socketcan").interface;

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(INTERFACE_PATH, get(INTERFACE_PATH).value.trim());
};

const BACKEND_NAMES: Record<can.bus.Backend, string> = { socketcan: "SocketCAN" };

const BackendField = Form.buildSelectField<can.bus.Backend>({
  fieldProps: { label: "Backend", padHelpText: false },
  inputProps: {
    resourceName: "backend",
    allowNone: false,
    children: can.bus.BACKENDS.map((backend) => (
      <Select.Item<can.bus.Backend> key={backend} itemKey={backend}>
        {BACKEND_NAMES[backend]}
      </Select.Item>
    )),
  },
});

const FD = can.bus.fdZ.parse({});

/** The CAN FD checkbox, and the bitrate of the data phase while it is on. */
const FDFields = (): ReactElement => {
  const { set } = Form.useContext();
  const fd = Form.useFieldValue(formPath.fd, { optional: true });
  return (
    <Flex.Box x>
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
    </Flex.Box>
  );
};

/** The connect form of a typed CAN bus. Closes with the key of the bus. */
const Connect = ({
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
    name: "CAN",
    rack: rackKey,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.CAN />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Interface">
              <Flex.Box x>
                <Form.TextField
                  path={INTERFACE_PATH}
                  label="Interface"
                  padHelpText={false}
                  required
                  inputProps={INTERFACE_INPUT_PROPS}
                />
                <BackendField path={formPath.adapter.backend} />
              </Flex.Box>
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Bus">
              <Flex.Box x>
                <Form.NumericField
                  path={formPath.bitrate}
                  label="Bitrate"
                  padHelpText={false}
                  inputProps={BITRATE_INPUT_PROPS}
                />
                <Form.CheckboxField
                  path={formPath.listenOnly}
                  label="Listen only"
                  padHelpText={false}
                />
              </Flex.Box>
              <FDFields />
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

const HEADER = ["Device", "Connect", "CAN bus"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Bus name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

const INTERFACE_INPUT_PROPS = { placeholder: "can0" } as const;

const BITRATE_INPUT_PROPS = { endContent: "bit/s" } as const;

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "CAN",
  title: "CAN bus",
  description: "Read and write ICD messages on a CAN bus.",
  icon: <Icon.CAN />,
  make: MAKE,
  location: { shape: "plain" },
  Connect,
  connectionless: true,
};
