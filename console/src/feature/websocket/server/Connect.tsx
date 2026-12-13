// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/websocket/server/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/websocket/server/types";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Form as PlatformForm } from "@/platform/form";
import { HTTP } from "@/platform/http";
import { Rack } from "@/platform/rack";
import { TLS } from "@/platform/tls";

const tlsPath = deep.variant(formPath.transport, "type", "tls");

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

/** The connect form of a typed WebSocket server. Closes with the key of the server. */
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
    beforeValidate,
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const name = Form.useFieldValue(formPath.name, { ctx: form });
  const rack = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "WebSocket",
    rack,
  });
  const transportType = Form.useFieldValue(formPath.transport.type, { ctx: form });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Network />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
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
                path={formPath.path}
                label="Path"
                padHelpText={false}
                inputProps={PATH_INPUT_PROPS}
              />
              <PlatformForm.KeyValueEditor
                path={formPath.query}
                resourceName="parameter"
                label="Query parameters"
                keyField="parameter"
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
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Authentication">
              <HTTP.AuthField
                path={formPath.auth}
                rack={rack}
                name={name || NETWORK_TITLE}
              />
            </Form.Section>
            <Form.Section title="Advanced">
              <PlatformForm.KeyValueEditor
                path={formPath.headers}
                resourceName="header"
                label="Headers"
                keyField="name"
              />
              <Form.NumericField
                path={formPath.maxMessageSize}
                label="Max message size"
                padHelpText={false}
                inputProps={MAX_MESSAGE_SIZE_INPUT_PROPS}
              />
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
  INTEGRATION_KEY,
);

const NETWORK_TITLE = "WebSocket server";

const HEADER = ["Device", "Connect", NETWORK_TITLE];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Server name",
  "aria-label": "Name",
} as const;

const PLAINTEXT_PORT = 80;

const TLS_PORT = 443;

// An empty path requests /.
const PATH_INPUT_PROPS = { placeholder: "/" } as const;

const MAX_MESSAGE_SIZE_INPUT_PROPS = {
  bounds: { lower: 1, upper: 256 * 1024 * 1024 },
  integer: true,
  unit: "B",
  endContent: "bytes",
  showDragHandle: false,
} as const;

const SelectTransport = (props: Select.ButtonsProps<tls.TransportType>) => (
  <Select.Buttons<tls.TransportType> {...props}>
    <Select.Item<tls.TransportType> itemKey="tls">TLS</Select.Item>
    <Select.Item<tls.TransportType> itemKey="plaintext">Plain text</Select.Item>
  </Select.Buttons>
);

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "WebSocket",
  title: NETWORK_TITLE,
  description: "Read and write ICD messages on a WebSocket connection.",
  icon: <Icon.Network />,
  make: MAKE,
  location: { shape: "address", hiddenSchemes: ["ws://", "wss://"] },
  Connect,
};
