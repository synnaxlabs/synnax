// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type http, TimeSpan } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/http/device";
import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  useForm,
} from "@/feature/http/server/queries";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const https = deep.variant(formPath.scheme, "type", "https");
/** The connect form of a typed HTTP server. Closes with the key of the server. */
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
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: Device.INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const rack = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: Device.INTEGRATION_KEY,
    name: "HTTP",
    rack,
  });
  const schemeType = Form.useFieldValue(formPath.scheme.type, { ctx: form });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.HTTP />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Flex.Box x>
                <Form.TextField
                  path={formPath.address.host}
                  label="Host"
                  padHelpText={false}
                  inputProps={HOST_INPUT_PROPS}
                />
                <PortField />
              </Flex.Box>
              <Form.TextField
                path={formPath.basePath}
                label="Base path"
                padHelpText={false}
                inputProps={BASE_PATH_INPUT_PROPS}
              />
              <Form.Field
                path={formPath.scheme.type}
                label="Scheme"
                padHelpText={false}
              >
                {({ value }) => (
                  <SelectScheme
                    value={value}
                    onChange={(type: http.server.SchemeType) =>
                      form.set(
                        formPath.scheme,
                        type === "https"
                          ? { type, certificateValidationDisabled: false }
                          : { type },
                      )
                    }
                  />
                )}
              </Form.Field>
              {schemeType === "https" && (
                <Form.CheckboxField
                  path={https.certificateValidationDisabled}
                  label="Skip certificate validation"
                  padHelpText={false}
                />
              )}
              <PlatformDevice.RackField integration={Device.INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Requests">
              <Flex.Box x>
                <Form.Field<number>
                  path={formPath.timeout}
                  label="Timeout"
                  padHelpText={false}
                >
                  {({ value, onChange, ...p }) => (
                    <Input.TimeSpan
                      {...p}
                      inline
                      unit={TimeSpan.SECOND}
                      precision={TimeSpan.NANOSECOND}
                      value={value}
                      onChange={onChange}
                      check={checkTimeout}
                    />
                  )}
                </Form.Field>
                <Form.NumericField
                  path={formPath.maxConcurrentRequests}
                  label="Max concurrent requests"
                  padHelpText={false}
                  inputProps={MAX_CONCURRENT_INPUT_PROPS}
                />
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
  Device.INTEGRATION_KEY,
);

const HEADER = ["Device", "Connect", "HTTP server"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Server name",
  "aria-label": "Name",
} as const;

const HOST_INPUT_PROPS = { autoFocus: true, placeholder: "www.example.com" } as const;

const PORT_INPUT_PROPS = {
  bounds: { lower: 1, upper: 65535 },
  integer: true,
  showDragHandle: false,
  placeholder: "Default",
} as const;

const BASE_PATH_INPUT_PROPS = { placeholder: "/api/v1" } as const;

const MAX_CONCURRENT_INPUT_PROPS = {
  bounds: { lower: 1, upper: 64 },
  integer: true,
} as const;

const checkTimeout = (span: TimeSpan): string | null => {
  if (span.lessThan(TimeSpan.milliseconds(10))) return "Timeout must be 10ms or more";
  if (span.greaterThan(TimeSpan.HOUR)) return "Timeout must be 1h or less";
  return null;
};

const SelectScheme = (props: Select.ButtonsProps<http.server.SchemeType>) => (
  <Select.Buttons<http.server.SchemeType> {...props}>
    <Select.Item<http.server.SchemeType> itemKey="https">HTTPS</Select.Item>
    <Select.Item<http.server.SchemeType> itemKey="http">HTTP</Select.Item>
  </Select.Buttons>
);

/** An empty port, held as NaN in the input, takes the default of the scheme. */
const PortField = (): ReactElement => (
  <Form.Field<number | undefined>
    path={formPath.address.port}
    label="Port"
    padHelpText={false}
    emptiable
  >
    {({ value, onChange, ...p }) => (
      <Input.Numeric
        {...p}
        {...PORT_INPUT_PROPS}
        value={value ?? NaN}
        emptyValue={NaN}
        onChange={(port) => onChange(Number.isNaN(port) ? undefined : port)}
      />
    )}
  </Form.Field>
);
