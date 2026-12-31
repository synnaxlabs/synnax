// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type mqtt, rack, type Synnax, TimeSpan } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/mqtt/broker/queries";
import { SCAN_TYPE } from "@/feature/mqtt/broker/scan";
import { Address } from "@/platform/address";
import { Device } from "@/platform/device";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

/** The name a rack lists in its integrations when its Driver runs MQTT. */
const INTEGRATION_KEY = rack.integrationZ.enum.mqtt;

const MAKE = "mqtt";

const DEFAULT_NAME = "MQTT";

const TITLE = "MQTT broker";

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
    />
  );
};

const SecurityFields = (): ReactElement => {
  const { set } = Form.useContext();
  const auth = Form.useFieldValue(path.auth.type);
  const name = Form.useFieldValue(path.name) || DEFAULT_NAME;
  const rack = Form.useFieldValue(path.rack);
  const handleAuth = (type: mqtt.broker.AuthType) =>
    set(path.auth, type === "none" ? { type } : { type, username: "" });
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Buttons<mqtt.broker.AuthType> value={auth} onChange={handleAuth}>
          <Select.Item<mqtt.broker.AuthType> itemKey="none">None</Select.Item>
          <Select.Item<mqtt.broker.AuthType> itemKey="username">Username</Select.Item>
        </Select.Buttons>
      </Input.Item>
      {auth === "username" && (
        <Secret.LoginField
          username={credentials.username}
          password={credentials.password}
          name={name}
          rack={rack}
          allowNone
        />
      )}
      <TLS.EncryptionField path={path.transport} rack={rack} name={name} />
    </>
  );
};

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

type SparkplugMode = mqtt.broker.SparkplugModeType;

const SparkplugFields = (): ReactElement => {
  const { set } = Form.useContext();
  const mode = Form.useFieldValue(path.sparkplug.mode.type);
  const handleMode = (type: SparkplugMode) =>
    set(path.sparkplug.mode, type === "primary" ? { type, hostId: "" } : { type });
  return (
    <>
      <Input.Item label="Role" padHelpText={false}>
        <Select.Buttons<SparkplugMode> value={mode} onChange={handleMode}>
          <Select.Item<SparkplugMode> itemKey="passive">Passive</Select.Item>
          <Select.Item<SparkplugMode> itemKey="primary">Primary host</Select.Item>
        </Select.Buttons>
      </Input.Item>
      {mode === "primary" && (
        <Form.TextField
          path={deep.variant(path.sparkplug.mode, "type", "primary").hostId}
          label="Host ID"
          padHelpText={false}
        />
      )}
      <Form.Field<string[]>
        path={path.sparkplug.groups}
        label="Groups"
        padHelpText={false}
        helpText="Separate groups with commas."
      >
        {renderGroups}
      </Form.Field>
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
    placeholder="Auto"
  />
);

const renderClientID = Component.renderProp(ClientIDInput);

const KEEP_ALIVE_MAX = TimeSpan.seconds(65535);

const checkKeepAlive = (span: TimeSpan): string | null => {
  if (span.lessThan(TimeSpan.SECOND)) return "Keep alive must be 1s or more";
  if (span.greaterThan(KEEP_ALIVE_MAX))
    return `Keep alive must be ${KEEP_ALIVE_MAX.toString()} or less`;
  if (!span.truncate(TimeSpan.SECOND).equals(span))
    return "Keep alive must be a whole number of seconds";
  return null;
};

const KeepAliveInput = (props: Input.Control<number>): ReactElement => (
  <Input.TimeSpan {...props} inline unit={TimeSpan.SECOND} check={checkKeepAlive} />
);

const renderKeepAlive = Component.renderProp(KeepAliveInput);

const CLIENT_ID_PATHS = [path.clientId];

const summarizeClientID: Form.OptionalSectionProps["summarize"] = (get) =>
  get(path.clientId, { optional: true })?.value ?? "auto";

const TIMING_PATHS = [path.keepAlive];

const summarizeTiming: Form.OptionalSectionProps["summarize"] = (get) =>
  `${new TimeSpan(get(path.keepAlive).value).toString()} keep alive`;

const SPARKPLUG_PATHS = [path.sparkplug.mode, path.sparkplug.groups];

const summarizeSparkplug: Form.OptionalSectionProps["summarize"] = (get) => {
  const { mode, groups } = get(path.sparkplug).value;
  const role = mode.type === "primary" ? "primary host" : "passive";
  return `${role}, ${groups.length === 0 ? "all groups" : groups.join(", ")}`;
};

// The Core gives the dial and the login at most this long each.
const STAGE_TIMEOUT = TimeSpan.seconds(10);
const MARGIN = TimeSpan.seconds(2);

const test = async (
  client: Synnax,
  { key, handle: _, status: __, ...broker }: FormValues,
): Promise<void> => {
  const { rack, auth, transport } = broker;
  await Device.testConnection(
    client,
    { type: SCAN_TYPE, rack },
    {
      timeout: STAGE_TIMEOUT.mult(2).add(MARGIN),
      // The key tells the Core which open connection is of this broker. A second login
      // with the same client ID would close it.
      args: { broker: key === "" ? broker : { key, ...broker } },
      sources: {
        secrets: [auth.type === "username" ? auth.password : undefined],
        certificates: [
          transport.type === "tls" ? transport.clientCertificate : undefined,
        ],
      },
    },
  );
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "MQTT",
  initialValues: ZERO_FORM_VALUES,
  test,
});

const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      fullHeight={Device.CONNECT_FULL_HEIGHT}
      {...result}
      icon={<Icon.Logo.MQTT />}
      title={TITLE}
      namePlaceholder="Broker name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <AddressField />
      </Form.Section>
      <Form.Section title="Security">
        <SecurityFields />
      </Form.Section>
      <Form.OptionalSection
        title="Client ID"
        paths={CLIENT_ID_PATHS}
        summarize={summarizeClientID}
        defaults={ZERO_FORM_VALUES}
      >
        <Form.Field<string | undefined>
          path={path.clientId}
          label="ID"
          padHelpText={false}
        >
          {renderClientID}
        </Form.Field>
      </Form.OptionalSection>
      <Form.OptionalSection
        title="Timing"
        paths={TIMING_PATHS}
        summarize={summarizeTiming}
        defaults={ZERO_FORM_VALUES}
      >
        <Form.Field<number>
          path={path.keepAlive}
          label="Keep alive"
          padHelpText={false}
        >
          {renderKeepAlive}
        </Form.Field>
      </Form.OptionalSection>
      <Form.OptionalSection
        title="Sparkplug B"
        paths={SPARKPLUG_PATHS}
        summarize={summarizeSparkplug}
        defaults={ZERO_FORM_VALUES}
      >
        <SparkplugFields />
      </Form.OptionalSection>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "MQTT",
  title: TITLE,
  description: "Subscribe and publish to topics on an MQTT broker, with Sparkplug B.",
  icon: <Icon.Logo.MQTT />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["mqtt://", "mqtts://"] },
  Connect,
};
