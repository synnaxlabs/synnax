// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type kafka, type Synnax, TimeSpan } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/kafka/cluster/queries";
import { INTEGRATION_KEY, MAKE, SCAN_TYPE } from "@/feature/kafka/cluster/scan";
import { Address } from "@/platform/address";
import { Device } from "@/platform/device";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const DEFAULT_NAME = "Kafka";

const TITLE = "Kafka cluster";

const DEFAULT_PORT = 9092;

const path = deep.path<FormValues>();

// Every mechanism but none carries credentials at the same paths.
const credentials = deep.variant(path.auth, "mechanism", "plain");

interface Focus {
  index: number;
  // A new generation remounts the focused row, so its host input takes focus again.
  generation: number;
}

/** One line for each broker. */
const BrokerFields = (): ReactElement => {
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
    <>
      {brokers.map((_, i) => {
        const focused = i === focus?.index;
        return (
          <Address.Field
            key={focused ? `focus-${focus.generation}` : i}
            path={path.brokers[i]}
            defaultPort={DEFAULT_PORT}
            autoFocus={focused}
          >
            {brokers.length > 1 && (
              <Button.Button
                variant="outlined"
                tooltip="Remove broker"
                aria-label="Remove broker"
                onClick={() => handleRemove(i)}
              >
                <Icon.Close />
              </Button.Button>
            )}
          </Address.Field>
        );
      })}
      <Form.Aligned x>
        <Button.Button variant="text" size="small" onClick={handleAdd}>
          <Icon.Add />
          Add broker
        </Button.Button>
      </Form.Aligned>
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

const SecurityFields = (): ReactElement => {
  const { set } = Form.useContext();
  const auth = Form.useFieldValue(path.auth);
  const name = Form.useFieldValue(path.name) || DEFAULT_NAME;
  const rack = Form.useFieldValue(path.rack);
  // The mechanisms with a login share its fields, so a switch keeps them.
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
        <Select.Buttons<kafka.cluster.AuthType>
          value={auth.mechanism}
          onChange={handleMechanism}
        >
          {MECHANISM_ITEMS}
        </Select.Buttons>
      </Input.Item>
      {auth.mechanism !== "none" && (
        <Secret.LoginField
          username={credentials.username}
          password={credentials.password}
          name={name}
          rack={rack}
        />
      )}
      <TLS.EncryptionField path={path.transport} rack={rack} name={name} />
    </>
  );
};

// The Core gives each stage of the test at most this long.
const STAGE_TIMEOUT = TimeSpan.seconds(5);
// The stages after a broker answers: TLS, the login, and the brokers of the cluster.
const STAGES = 3;
const MARGIN = TimeSpan.seconds(2);

const test = async (
  client: Synnax,
  { key: _, handle: __, status: ___, ...cluster }: FormValues,
): Promise<void> => {
  const { rack, brokers, auth, transport } = cluster;
  await Device.testConnection(
    client,
    { type: SCAN_TYPE, rack },
    {
      // The Core dials the brokers one after another until one answers.
      timeout: STAGE_TIMEOUT.mult(brokers.length + STAGES).add(MARGIN),
      args: { cluster },
      sources: {
        secrets: [auth.mechanism === "none" ? undefined : auth.password],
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
  name: "Kafka",
  initialValues: ZERO_FORM_VALUES,
  test,
});

const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      fullHeight={FULL_HEIGHT}
      {...result}
      icon={<Icon.Logo.Kafka />}
      title={TITLE}
      namePlaceholder="Cluster name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <BrokerFields />
      </Form.Section>
      <Form.Section title="Security">
        <SecurityFields />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "Kafka",
  title: TITLE,
  description: "Consume and produce messages on Kafka topics.",
  icon: <Icon.Logo.Kafka />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "list" },
  Connect,
};

/** The height with every choice shown, in pixels. */
const FULL_HEIGHT = 651;
