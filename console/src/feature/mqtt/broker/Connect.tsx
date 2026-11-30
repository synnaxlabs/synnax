// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { mqtt, tls } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/mqtt/broker/queries";
import { Address } from "@/platform/address";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const INTEGRATION = "mqtt";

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

const PasswordFields = (): ReactElement => {
  const { set, remove } = Form.useContext();
  const password = Form.useFieldValue(credentials.password, { optional: true });
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  const handlePresent = (present: boolean) =>
    present ? set(credentials.password, "") : remove(credentials.password);
  return (
    <>
      <Input.Item label="Password" padHelpText={false}>
        <Input.Checkbox value={password != null} onChange={handlePresent} />
      </Input.Item>
      {password != null && (
        <Flex.Box grow>
          <Secret.Field
            path={deep.present(credentials.password)}
            label="Password secret"
            defaultName={`${name || DEFAULT_NAME} password`}
            rack={rack}
            padHelpText={false}
            required
          />
        </Flex.Box>
      )}
    </>
  );
};

const AuthFields = (): ReactElement => {
  const { set } = Form.useContext();
  const auth = Form.useFieldValue(path.auth);
  const handleType = (type: mqtt.broker.AuthType) =>
    set(path.auth, type === "none" ? { type } : { type, username: "" });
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
        <Flex.Box x>
          <Form.TextField
            path={credentials.username}
            label="Username"
            padHelpText={false}
            grow
            inputProps={USERNAME_INPUT_PROPS}
          />
          <PasswordFields />
        </Flex.Box>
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
    </>
  );
};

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
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION,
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
              <PlatformDevice.RackField integration={INTEGRATION} />
            </Form.Section>
            <Form.Section title="Security">
              <TransportFields />
              <AuthFields />
            </Form.Section>
            <Form.Section title="Sparkplug B">
              <SparkplugFields />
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

export const useConnectModal = PlatformDevice.createConnectModal(Connect, INTEGRATION);

const HEADER = ["MQTT broker", "Connect"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Broker name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

const USERNAME_INPUT_PROPS = { placeholder: "username" } as const;

const HOST_ID_INPUT_PROPS = { placeholder: "primary-host" } as const;
