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
import { Device as PDevice, type Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type Device,
  INTEGRATION_KEY,
  MAKE,
  SCHEMAS,
  ZERO_PROPERTIES,
} from "@/feature/can/device/types";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const path = deep.path<Device>();

const INITIAL_VALUES: Device = {
  key: "",
  name: "",
  make: MAKE,
  model: MAKE,
  location: "",
  properties: ZERO_PROPERTIES,
  rack: 0,
  configured: true,
};

const useForm = PDevice.createForm(SCHEMAS, INITIAL_VALUES);

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<
  PDevice.RetrieveQuery,
  PDevice.FormSchema<typeof SCHEMAS>
>) => {
  const port = get(path.properties.port).value.trim();
  set(path.properties.port, port);
  set(path.location, port);
};

const BACKEND_NAMES: Record<can.Backend, string> = { socketcan: "SocketCAN" };

const BackendField = Form.buildSelectField<can.Backend>({
  fieldProps: { label: "Backend", padHelpText: false },
  inputProps: {
    resourceName: "backend",
    allowNone: false,
    children: can.BACKENDS.map((backend) => (
      <Select.Item<can.Backend> key={backend} itemKey={backend}>
        {BACKEND_NAMES[backend]}
      </Select.Item>
    )),
  },
});

const FD = can.fdZ.parse({});

/** The CAN FD checkbox, and the bitrate of the data phase while it is on. */
const FDFields = (): ReactElement => {
  const { set } = Form.useContext();
  const fd = Form.useFieldValue(path.properties.fd, { optional: true });
  return (
    <Flex.Box x>
      <Input.Item label="CAN FD" padHelpText={false}>
        <Input.Checkbox
          value={fd != null}
          onChange={(on) => set(path.properties.fd, on ? FD : undefined)}
        />
      </Input.Item>
      {fd != null && (
        <Form.NumericField
          path={deep.present(path.properties.fd).dataBitrate}
          label="Data bitrate"
          padHelpText={false}
          inputProps={BITRATE_INPUT_PROPS}
        />
      )}
    </Flex.Box>
  );
};

export const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps) => {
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
      close(get(path.key).value);
    },
  });
  const rackKey = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "CAN",
    rack: rackKey,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.CAN />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<PDevice.FormSchema<typeof SCHEMAS>> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Port">
              <Flex.Box x>
                <Form.TextField
                  path={path.properties.port}
                  label="Port"
                  padHelpText={false}
                  required
                  inputProps={PORT_INPUT_PROPS}
                />
                <BackendField path={path.properties.backend} />
              </Flex.Box>
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Bus">
              <Flex.Box x>
                <Form.NumericField
                  path={path.properties.bitrate}
                  label="Bitrate"
                  padHelpText={false}
                  inputProps={BITRATE_INPUT_PROPS}
                />
                <Form.CheckboxField
                  path={path.properties.listenOnly}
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

const PORT_INPUT_PROPS = { placeholder: "can0" } as const;

const BITRATE_INPUT_PROPS = { endContent: "bit/s" } as const;
