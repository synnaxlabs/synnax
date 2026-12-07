// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/server/Connect.css";

import { type http, TimeSpan, type tls } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/http/device";
import { HealthCheckSection } from "@/feature/http/server/HealthCheck";
import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  useForm,
} from "@/feature/http/server/queries";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const tlsPath = deep.variant(formPath.transport, "type", "tls");
const bearer = deep.variant(formPath.auth, "type", "bearer");
const basic = deep.variant(formPath.auth, "type", "basic");
const header = deep.variant(formPath.auth, "type", "api_key_header");
const query = deep.variant(formPath.auth, "type", "api_key_query_param");

/** The auth choices the form shows. An API key is one choice sent two ways. */
type AuthKind = "none" | "bearer" | "api_key" | "basic";

type SendAs = "header" | "query_param";

const kindOf = (type: http.server.AuthType): AuthKind =>
  type === "api_key_header" || type === "api_key_query_param" ? "api_key" : type;

const ZERO_AUTHS: Record<AuthKind, http.server.Auth> = {
  none: { type: "none" },
  bearer: { type: "bearer", token: "" },
  api_key: { type: "api_key_header", key: "", header: "" },
  basic: { type: "basic", username: "", password: "" },
};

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
  const name = Form.useFieldValue(formPath.name, { ctx: form });
  const rack = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: Device.INTEGRATION_KEY,
    name: "HTTP",
    rack,
  });
  const transportType = Form.useFieldValue(formPath.transport.type, { ctx: form });
  const authType = Form.useFieldValue(formPath.auth.type, { ctx: form });
  const secretField = (role: string) => ({
    defaultName: `${name || INITIAL_VALUES.name} ${role}`,
    rack,
    padHelpText: false,
    allowNone: false,
  });

  // A new send-as keeps the key, since both API key variants hold one.
  const handleSendAs = (sendAs: SendAs) => {
    const auth = form.get(formPath.auth).value;
    const key = "key" in auth ? auth.key : "";
    form.set(
      formPath.auth,
      sendAs === "header"
        ? { type: "api_key_header", key, header: "" }
        : { type: "api_key_query_param", key, parameter: "" },
    );
  };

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
                hostPlaceholder="www.example.com"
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
              <Form.Field path={formPath.auth.type} label="Type" padHelpText={false}>
                {({ value }) => (
                  <SelectAuthKind
                    value={kindOf(value)}
                    onChange={(kind: AuthKind) =>
                      form.set(formPath.auth, ZERO_AUTHS[kind])
                    }
                  />
                )}
              </Form.Field>
              {authType === "bearer" && (
                <Secret.Field
                  path={bearer.token}
                  label="Token"
                  {...secretField("token")}
                />
              )}
              {authType === "basic" && (
                <Form.Field<string>
                  path={basic.username}
                  label="Username"
                  padHelpText={false}
                  emptiable
                >
                  {renderLogin}
                </Form.Field>
              )}
              {kindOf(authType) === "api_key" && (
                <>
                  <Input.Item label="Key location" padHelpText={false}>
                    <SelectSendAs
                      value={authType === "api_key_header" ? "header" : "query_param"}
                      onChange={handleSendAs}
                    />
                  </Input.Item>
                  {authType === "api_key_header" ? (
                    <Form.TextField
                      path={header.header}
                      label="Header"
                      padHelpText={false}
                      inputProps={HEADER_INPUT_PROPS}
                    />
                  ) : (
                    <Form.TextField
                      path={query.parameter}
                      label="Parameter"
                      padHelpText={false}
                      inputProps={PARAMETER_INPUT_PROPS}
                    />
                  )}
                  <Secret.Field
                    path={authType === "api_key_header" ? header.key : query.key}
                    label="Key"
                    {...secretField("API key")}
                  />
                </>
              )}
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

const BASE_PATH_INPUT_PROPS = { placeholder: "/api/v1" } as const;

const USERNAME_INPUT_PROPS = { placeholder: "user@example.com" } as const;

/** The basic auth username and password, equally wide on one line. */
const LoginField = ({ value, onChange }: Input.Control<string>): ReactElement => {
  const name = Form.useFieldValue(formPath.name);
  const rack = Form.useFieldValue(formPath.rack);
  return (
    <div className={CSS.BE("http-server-connect", "login")}>
      <Input.Text {...USERNAME_INPUT_PROPS} value={value} onChange={onChange} />
      <Secret.Field
        path={basic.password}
        label="Password"
        defaultName={`${name || INITIAL_VALUES.name} password`}
        rack={rack}
        padHelpText={false}
        allowNone={false}
      />
    </div>
  );
};

const renderLogin = Component.renderProp(LoginField);

const HEADER_INPUT_PROPS = { placeholder: "X-API-Key" } as const;

const PARAMETER_INPUT_PROPS = { placeholder: "key" } as const;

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

const SelectAuthKind = (props: Select.ButtonsProps<AuthKind>) => (
  <Select.Buttons<AuthKind> {...props}>
    <Select.Item<AuthKind> itemKey="none">None</Select.Item>
    <Select.Item<AuthKind> itemKey="bearer">Bearer token</Select.Item>
    <Select.Item<AuthKind> itemKey="api_key">API key</Select.Item>
    <Select.Item<AuthKind> itemKey="basic">Basic</Select.Item>
  </Select.Buttons>
);

const SelectSendAs = (props: Select.ButtonsProps<SendAs>) => (
  <Select.Buttons<SendAs> {...props}>
    <Select.Item<SendAs> itemKey="header">Header</Select.Item>
    <Select.Item<SendAs> itemKey="query_param">Query parameter</Select.Item>
  </Select.Buttons>
);
