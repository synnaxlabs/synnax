// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, type tls } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/http/device";
import { HealthCheckSection } from "@/feature/http/server/HealthCheck";
import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/http/server/queries";
import { testConnection } from "@/feature/http/server/testConnection";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { HTTP as PlatformHTTP } from "@/platform/http";
import { Rack } from "@/platform/rack";
import { TLS } from "@/platform/tls";

const tlsPath = deep.variant(formPath.transport, "type", "tls");

/** The connect form of a typed HTTP server. Closes with the key of the server. */
const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps): ReactElement => {
  const { capture } = Analytics.use();
  const addStatus = Status.useAdder();
  // A failed test does not block the save: the server can be down, or not yet
  // reachable from the Driver. A warning shows the failure after the form closes.
  const warnOnFailedTest = async ({
    client,
    value,
  }: Flux.FormBeforeSaveParams<RetrieveQuery, typeof formSchema>): Promise<boolean> => {
    const { key: _, status: __, ...server } = value();
    let failure: string;
    try {
      const res = await testConnection(client, server);
      if (res.variant !== "error") return true;
      failure = [res.message, res.description].filter(Boolean).join(": ");
    } catch (e) {
      failure = e instanceof Error ? e.message : String(e);
    }
    addStatus({
      variant: "warning",
      name: server.name,
      message: "Failed to connect to server",
      description: failure,
    });
    return true;
  };
  const {
    form,
    save,
    status: stat,
    variant,
  } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...INITIAL_VALUES, rack: defaultRack ?? 0 },
    beforeSave: warnOnFailedTest,
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: Device.INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const name = Form.useFieldValue(formPath.name, { ctx: form });
  const rack = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: Device.INTEGRATION_KEY,
    name: "HTTP",
    rack,
  });
  const transportType = Form.useFieldValue(formPath.transport.type, { ctx: form });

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
              <Address.Field
                path={formPath.address}
                defaultPort={transportType === "tls" ? TLS_PORT : PLAINTEXT_PORT}
                autoFocus
              />
              <Form.TextField
                path={formPath.basePath}
                label="Base path"
                padHelpText={false}
                inputProps={BASE_PATH_INPUT_PROPS}
              />
              <Form.Field
                path={formPath.transport.type}
                label="Transport"
                padHelpText={false}
              >
                {({ value }) => (
                  <SelectTransport
                    value={value}
                    onChange={(type: tls.TransportType) =>
                      form.set(
                        formPath.transport,
                        type === "tls"
                          ? { type, serverTrust: { type: "system_roots" } }
                          : { type },
                      )
                    }
                  />
                )}
              </Form.Field>
              {transportType === "tls" && (
                <TLS.Field path={tlsPath} rack={rack} name={name} />
              )}
              <PlatformDevice.RackField integration={Device.INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Authentication">
              <PlatformHTTP.AuthField
                path={formPath.auth}
                rack={rack}
                name={name || INITIAL_VALUES.name}
              />
            </Form.Section>
            <HealthCheckSection />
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

export const NETWORK: PlatformDevice.Network = {
  key: Device.INTEGRATION_KEY,
  name: "HTTP",
  title: "HTTP server",
  description: "Poll and send messages to an HTTP API.",
  icon: <Icon.Logo.HTTP />,
  make: Device.MAKE,
  scanType: Device.SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["http://", "https://"] },
  Connect,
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

const PLAINTEXT_PORT = 80;

const TLS_PORT = 443;

const BASE_PATH_INPUT_PROPS = { placeholder: "None" } as const;

const MAX_CONCURRENT_INPUT_PROPS = {
  bounds: { lower: 1, upper: 64 },
  integer: true,
} as const;

const checkTimeout = (span: TimeSpan): string | null => {
  if (span.lessThan(TimeSpan.milliseconds(10))) return "Timeout must be 10ms or more";
  if (span.greaterThan(TimeSpan.HOUR)) return "Timeout must be 1h or less";
  return null;
};

const SelectTransport = (props: Select.ButtonsProps<tls.TransportType>) => (
  <Select.Buttons<tls.TransportType> {...props}>
    <Select.Item<tls.TransportType> itemKey="tls">TLS</Select.Item>
    <Select.Item<tls.TransportType> itemKey="plaintext">Plain text</Select.Item>
  </Select.Buttons>
);
