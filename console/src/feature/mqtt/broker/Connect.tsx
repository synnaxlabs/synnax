// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/broker/Connect.css";

import { type mqtt, TimeSpan, type tls } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/mqtt/broker/queries";
import { SCAN_TYPE } from "@/feature/mqtt/broker/scan";
import { Address } from "@/platform/address";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

/** The name a rack lists in its integrations when its Driver runs MQTT. */
const INTEGRATION_KEY = "mqtt";

const MAKE = "mqtt";

const DEFAULT_NAME = "MQTT";

const PLAINTEXT_PORT = 1883;

const TLS_PORT = 8883;

const path = deep.path<FormValues>();

const credentials = deep.variant(path.auth, "type", "username");

const AddressField = (): ReactElement => {
  const transport = Form.useFieldValue(path.transport);
  return (
    <Address.Field
      path={path.address}
      defaultPort={transport.type === "tls" ? TLS_PORT : PLAINTEXT_PORT}
      hostPlaceholder="broker.example.com"
    />
  );
};

const TRANSPORT_ITEMS = (
  <>
    <Select.Item itemKey="plaintext">Plaintext</Select.Item>
    <Select.Item itemKey="tls">TLS</Select.Item>
  </>
);

const TransportFields = (): ReactElement => {
  const { set } = Form.useContext();
  const transport = Form.useFieldValue(path.transport);
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  const handleType = (type: tls.TransportType) =>
    set(
      path.transport,
      type === "tls" ? { type, serverTrust: { type: "system_roots" } } : { type },
    );
  return (
    <>
      <Input.Item label="Transport" padHelpText={false}>
        <Select.Simple<tls.TransportType>
          value={transport.type}
          onChange={handleType}
          resourceName="transport"
        >
          {TRANSPORT_ITEMS}
        </Select.Simple>
      </Input.Item>
      {transport.type === "tls" && (
        <TLS.Field
          path={deep.variant(path.transport, "type", "tls")}
          rack={rack}
          name={name || DEFAULT_NAME}
        />
      )}
    </>
  );
};

const AUTH_ITEMS = (
  <>
    <Select.Item itemKey="none">None</Select.Item>
    <Select.Item itemKey="username">Username</Select.Item>
  </>
);

const LoginField = ({ value, onChange }: Input.Control<string>): ReactElement => {
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  return (
    <div className={CSS.BE("mqtt-connect", "login")}>
      <Input.Text value={value} onChange={onChange} placeholder="username" />
      <Secret.Field
        path={credentials.password}
        label="Password"
        defaultName={`${name || DEFAULT_NAME} password`}
        rack={rack}
        padHelpText={false}
        allowNone
      />
    </div>
  );
};

const renderLogin = Component.renderProp(LoginField);

const AuthFields = (): ReactElement => {
  const { set } = Form.useContext();
  const auth = Form.useFieldValue(path.auth);
  const handleType = (type: mqtt.broker.AuthType) =>
    set(path.auth, type === "none" ? { type } : { type, username: "", password: "" });
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Simple<mqtt.broker.AuthType>
          value={auth.type}
          onChange={handleType}
          resourceName="authentication"
        >
          {AUTH_ITEMS}
        </Select.Simple>
      </Input.Item>
      {auth.type === "username" && (
        <Form.Field<string>
          path={credentials.username}
          label="Username"
          padHelpText={false}
          emptiable
        >
          {renderLogin}
        </Form.Field>
      )}
    </>
  );
};

const MODE_ITEMS = (
  <>
    <Select.Item itemKey="passive">Passive</Select.Item>
    <Select.Item itemKey="primary">Primary host</Select.Item>
  </>
);

const parseGroups = (text: string): string[] =>
  text
    .split(",")
    .map((group) => group.trim())
    .filter((group) => group !== "");

const GroupsInput = ({
  value,
  onChange,
  ...rest
}: Input.Control<string[]>): ReactElement => (
  <Input.Text
    {...rest}
    value={value.join(", ")}
    onChange={(text) => onChange(parseGroups(text))}
    onlyChangeOnBlur
    placeholder="All groups"
  />
);

const renderGroups = Component.renderProp(GroupsInput);

const SparkplugFields = (): ReactElement => {
  const { set } = Form.useContext();
  const mode = Form.useFieldValue(path.sparkplug.mode);
  const handleType = (type: mqtt.broker.SparkplugModeType) =>
    set(path.sparkplug.mode, type === "primary" ? { type, hostId: "" } : { type });
  return (
    <>
      <Input.Item label="Sparkplug mode" padHelpText={false}>
        <Select.Simple<mqtt.broker.SparkplugModeType>
          value={mode.type}
          onChange={handleType}
          resourceName="Sparkplug mode"
        >
          {MODE_ITEMS}
        </Select.Simple>
      </Input.Item>
      {mode.type === "primary" && (
        <Form.TextField
          path={deep.variant(path.sparkplug.mode, "type", "primary").hostId}
          label="Host ID"
          padHelpText={false}
          inputProps={HOST_ID_INPUT_PROPS}
        />
      )}
      <Form.Field<string[]>
        path={path.sparkplug.groups}
        label="Groups"
        padHelpText={false}
      >
        {renderGroups}
      </Form.Field>
      <Text.Text level="small" color={9}>
        Separate groups with commas, or leave them empty to browse every group.
      </Text.Text>
    </>
  );
};

const ClientIDInput = ({
  value,
  onChange,
  ...rest
}: Input.Control<string | undefined>): ReactElement => (
  <Input.Text
    {...rest}
    value={value ?? ""}
    onChange={(text) => onChange(text === "" ? undefined : text)}
    placeholder="Derived"
  />
);

const renderClientID = Component.renderProp(ClientIDInput);

const KEEP_ALIVE_MAX = TimeSpan.seconds(65535);

const checkKeepAlive = (span: TimeSpan): string | null => {
  if (span.lessThan(TimeSpan.SECOND)) return "Keep alive must be 1s or more";
  if (span.greaterThan(KEEP_ALIVE_MAX))
    return `Keep alive must be ${Input.formatTimeSpan(KEEP_ALIVE_MAX)} or less`;
  if (!span.truncate(TimeSpan.SECOND).equals(span))
    return "Keep alive must be a whole number of seconds";
  return null;
};

const KeepAliveInput = (props: Input.Control<number>): ReactElement => (
  <Input.TimeSpan {...props} inline unit={TimeSpan.SECOND} check={checkKeepAlive} />
);

const renderKeepAlive = Component.renderProp(KeepAliveInput);

const AdvancedFields = (): ReactElement => (
  <>
    <Flex.Box x>
      <Form.Field<string | undefined>
        path={path.clientId}
        label="Client ID"
        padHelpText={false}
      >
        {renderClientID}
      </Form.Field>
      <Form.Field<number> path={path.keepAlive} label="Keep alive" padHelpText={false}>
        {renderKeepAlive}
      </Form.Field>
    </Flex.Box>
    <Text.Text level="small" color={9}>
      An empty client ID gives a stable ID made from the broker.
    </Text.Text>
  </>
);

const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps): ReactElement => {
  const { form, save, status, variant } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...ZERO_FORM_VALUES, rack: defaultRack ?? 0 },
    afterSave: ({ get }) => close(get(path.key).value),
  });
  const rack = Form.useFieldValue(path.rack, { ctx: form });
  const clientId = Form.useFieldValue(path.clientId, { ctx: form });
  const keepAlive = Form.useFieldValue(path.keepAlive, { ctx: form });
  const [advanced, setAdvanced] = useState<boolean | null>(null);
  // A broker with custom settings opens the section once, so that edits to them do not
  // close it.
  if (
    advanced == null &&
    (clientId != null || keepAlive !== ZERO_FORM_VALUES.keepAlive)
  )
    setAdvanced(true);
  const advancedShown = advanced === true;
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "MQTT",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.MQTT />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <AddressField />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Security">
              <TransportFields />
              <AuthFields />
            </Form.Section>
            <Form.Section title="Sparkplug B">
              <SparkplugFields />
            </Form.Section>
            <Form.Section
              title="Advanced"
              actions={
                <Button.Button
                  variant="text"
                  size="small"
                  onClick={() => setAdvanced(!advancedShown)}
                  aria-expanded={advancedShown}
                >
                  {advancedShown ? "Hide" : "Show"}
                </Button.Button>
              }
            >
              {advancedShown && <AdvancedFields />}
            </Form.Section>
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <PlatformDevice.ConnectFooter
        reason={reason}
        variant={variant}
        message={status.description}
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

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "MQTT",
  title: "MQTT broker",
  description: "Subscribe and publish to topics on an MQTT broker, with Sparkplug B.",
  icon: <Icon.Logo.MQTT />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["mqtt://", "mqtts://"] },
  Connect,
};

const HEADER = ["MQTT broker", "Connect"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Broker name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

const HOST_ID_INPUT_PROPS = { placeholder: "primary-host" } as const;
