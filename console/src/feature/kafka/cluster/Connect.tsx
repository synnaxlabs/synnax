// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { kafka } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/kafka/cluster/queries";
import { INTEGRATION_KEY, MAKE, SCAN_TYPE } from "@/feature/kafka/cluster/scan";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const DEFAULT_NAME = "Kafka";

const DEFAULT_PORT = 9092;

const path = deep.path<FormValues>();

// Every mechanism but none carries credentials at the same paths.
const credentials = deep.variant(path.auth, "mechanism", "plain");

interface Focus {
  index: number;
  // A new generation remounts the focused row, so its host input takes focus again.
  generation: number;
}

const BrokersField = (): ReactElement => {
  const { set } = Form.useContext();
  const brokers = Form.useFieldValue(path.brokers);
  const [focus, setFocus] = useState<Focus | null>(null);
  const focusOn = (index: number) =>
    setFocus((prev) => ({ index, generation: (prev?.generation ?? 0) + 1 }));
  const handleAdd = () => {
    set(path.brokers, [...brokers, { host: "" }]);
    focusOn(brokers.length);
  };
  const handleRemove = (i: number) => {
    set(
      path.brokers,
      brokers.filter((__, j) => j !== i),
    );
    focusOn(Math.min(i, brokers.length - 2));
  };
  return (
    <Flex.Box y gap="small">
      {brokers.map((_, i) => {
        const focused = i === focus?.index;
        return (
          <Flex.Box x key={focused ? `focus-${focus.generation}` : i} align="end">
            <Flex.Box grow>
              <Address.Field
                path={path.brokers[i]}
                defaultPort={DEFAULT_PORT}
                autoFocus={focused}
              />
            </Flex.Box>
            {brokers.length > 1 && (
              <Button.Button
                variant="text"
                size="small"
                tooltip="Remove broker"
                aria-label="Remove broker"
                onClick={() => handleRemove(i)}
              >
                <Icon.Close />
              </Button.Button>
            )}
          </Flex.Box>
        );
      })}
      <Flex.Box x>
        <Button.Button variant="text" size="small" onClick={handleAdd}>
          <Icon.Add />
          Add broker
        </Button.Button>
      </Flex.Box>
    </Flex.Box>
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
  const handleType = (type: kafka.cluster.TransportType) =>
    set(
      path.transport,
      type === "tls" ? { type, serverTrust: { type: "system_roots" } } : { type },
    );
  return (
    <>
      <Input.Item label="Transport" padHelpText={false}>
        <Select.Simple<kafka.cluster.TransportType>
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

const MECHANISM_ITEMS = (
  <>
    <Select.Item itemKey="none">None</Select.Item>
    <Select.Item itemKey="plain">PLAIN</Select.Item>
    <Select.Item itemKey="scram_sha_256">SCRAM-SHA-256</Select.Item>
    <Select.Item itemKey="scram_sha_512">SCRAM-SHA-512</Select.Item>
  </>
);

const AuthFields = (): ReactElement => {
  const { set } = Form.useContext();
  const auth = Form.useFieldValue(path.auth);
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  const handleMechanism = (mechanism: kafka.cluster.AuthType) =>
    set(
      path.auth,
      mechanism === "none"
        ? { mechanism }
        : {
            mechanism,
            username: "username" in auth ? auth.username : "",
            password: "password" in auth ? auth.password : "",
          },
    );
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Simple<kafka.cluster.AuthType>
          value={auth.mechanism}
          onChange={handleMechanism}
          resourceName="mechanism"
        >
          {MECHANISM_ITEMS}
        </Select.Simple>
      </Input.Item>
      {auth.mechanism !== "none" && (
        <Flex.Box x>
          <Form.TextField
            path={credentials.username}
            label="Username"
            padHelpText={false}
            grow
            required
          />
          <Flex.Box grow>
            <Secret.Field
              path={credentials.password}
              label="Password"
              defaultName={`${name || DEFAULT_NAME} password`}
              rack={rack}
              padHelpText={false}
              required
            />
          </Flex.Box>
        </Flex.Box>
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
  const { capture } = Analytics.use();
  const { form, save, status, variant } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...ZERO_FORM_VALUES, rack: defaultRack ?? 0 },
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(path.key).value);
    },
  });
  const rack = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "Kafka",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.Kafka />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <BrokersField />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Security">
              <TransportFields />
              <AuthFields />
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
  name: "Kafka",
  title: "Kafka cluster",
  description: "Consume and produce messages on Kafka topics.",
  icon: <Icon.Logo.Kafka />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "list" },
  Connect,
};

const HEADER = ["Kafka cluster", "Connect"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Cluster name",
  "aria-label": "Name",
  autoFocus: true,
} as const;
