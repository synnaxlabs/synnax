// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift, type Synnax, TimeSpan } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/sift/environment/queries";
import { INTEGRATION, MAKE } from "@/feature/sift/environment/scan";
import { Device } from "@/platform/device";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const DEFAULT_NAME = "Sift";

const PORTS = { plaintext: 443, tls: 443 } as const;

const SCHEMES = { plaintext: "http", tls: "https" } as const;

const URL_PORTS = { plaintext: 80 } as const;

const path = deep.path<FormValues>();

const EncryptionFields = (): ReactElement => {
  const name = Form.useFieldValue(path.name) || DEFAULT_NAME;
  const rack = Form.useFieldValue(path.rack);
  return <TLS.EncryptionField path={path.transport} rack={rack} name={name} />;
};

const APIKeyField = (): ReactElement => {
  const name = Form.useFieldValue(path.name) || DEFAULT_NAME;
  const rack = Form.useFieldValue(path.rack);
  return (
    <Secret.Field
      path={path.apiKey}
      label="API key"
      defaultName={`${name} API key`}
      rack={rack}
      padHelpText={false}
      required
    />
  );
};

// The Core gives the test at most 10 s.
const TEST_TIMEOUT = TimeSpan.seconds(12);

const test = async (
  client: Synnax,
  { key: _, handle: __, status: ___, ...environment }: FormValues,
): Promise<void> => {
  const { rack, apiKey, transport } = environment;
  await Device.testConnection(
    client,
    { type: sift.SCAN_TYPE, rack },
    {
      timeout: TEST_TIMEOUT,
      args: { environment },
      sources: {
        secrets: [apiKey],
        certificates: [
          transport.type === "tls" ? transport.clientCertificate : undefined,
        ],
      },
    },
  );
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION,
  name: "Sift",
  initialValues: ZERO_FORM_VALUES,
  test,
});

export const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      {...result}
      icon={<Icon.Logo.Sift />}
      title="Sift environment"
      namePlaceholder="Environment name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION} />
        <TLS.AddressField
          path={path.address}
          transport={path.transport}
          ports={PORTS}
          schemes={SCHEMES}
          urlPorts={URL_PORTS}
        />
      </Form.Section>
      <Form.Section title="Security">
        <APIKeyField />
        <EncryptionFields />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION);

export const NETWORK: Device.Network = {
  key: INTEGRATION,
  name: "Sift",
  title: "Sift",
  description: "Send live and recorded data to Sift for review.",
  icon: <Icon.Logo.Sift />,
  make: MAKE,
  scanType: sift.SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["https://", "http://"] },
  Connect,
};
