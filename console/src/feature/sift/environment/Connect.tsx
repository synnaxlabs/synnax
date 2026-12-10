// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { sift } from "@synnaxlabs/client";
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
} from "@/feature/sift/environment/queries";
import { INTEGRATION, MAKE, SCAN_TYPE } from "@/feature/sift/environment/scan";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const DEFAULT_NAME = "Sift";

const DEFAULT_PORT = 443;

const path = deep.path<FormValues>();

const TRANSPORT_ITEMS = (
  <>
    <Select.Item itemKey="tls">TLS</Select.Item>
    <Select.Item itemKey="plaintext">Plaintext</Select.Item>
  </>
);

const TransportFields = (): ReactElement => {
  const { set } = Form.useContext();
  const transport = Form.useFieldValue(path.transport);
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  const handleType = (type: sift.environment.TransportType) =>
    set(
      path.transport,
      type === "tls" ? { type, serverTrust: { type: "system_roots" } } : { type },
    );
  return (
    <>
      <Input.Item label="Transport" padHelpText={false}>
        <Select.Simple<sift.environment.TransportType>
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

const APIKeyField = (): ReactElement => {
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  return (
    <Secret.Field
      path={path.apiKey}
      label="API key"
      defaultName={`${name || DEFAULT_NAME} API key`}
      rack={rack}
      padHelpText={false}
      required
    />
  );
};

export const Connect = ({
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
      if (deviceKey == null) capture("device_connected", { integration: INTEGRATION });
      close(get(path.key).value);
    },
  });
  const rack = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION,
    name: "Sift",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.Sift />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Address.Field path={path.address} defaultPort={DEFAULT_PORT} />
              <APIKeyField />
              <PlatformDevice.RackField integration={INTEGRATION} />
            </Form.Section>
            <Form.Section title="Security">
              <TransportFields />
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

const HEADER = ["Sift environment", "Connect"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Environment name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION,
  name: "Sift",
  title: "Sift",
  description: "Send live and recorded data to Sift for review.",
  icon: <Icon.Logo.Sift />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["https://", "http://"] },
  Connect,
};
