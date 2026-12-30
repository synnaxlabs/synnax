// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Flux } from "@synnaxlabs/pluto";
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
import { Device } from "@/platform/device";
import { Form as PlatformForm } from "@/platform/form";
import { HTTP } from "@/platform/http";
import { TLS } from "@/platform/tls";

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "WebSocket",
  initialValues: INITIAL_VALUES,
  beforeValidate,
});

const AddressField = (): ReactElement => {
  const transport = Form.useFieldValue(formPath.transport.type);
  return (
    <Address.Field
      path={formPath.address}
      defaultPort={transport === "tls" ? TLS_PORT : PLAINTEXT_PORT}
    />
  );
};

const SecurityFields = (): ReactElement => {
  const name = Form.useFieldValue(formPath.name) || TITLE;
  const rack = Form.useFieldValue(formPath.rack);
  return (
    <>
      <HTTP.AuthenticationField path={formPath.auth} rack={rack} name={name} />
      <TLS.EncryptionField path={formPath.transport} rack={rack} name={name} />
    </>
  );
};

/** The connect form of a typed WebSocket server. Closes with the key of the server. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      fullHeight={Device.CONNECT_FULL_HEIGHT}
      {...result}
      icon={<Icon.Network />}
      title={TITLE}
      namePlaceholder="Server name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <AddressField />
        <Form.TextField
          path={formPath.path}
          label="Path"
          padHelpText={false}
          inputProps={PATH_INPUT_PROPS}
        />
      </Form.Section>
      <Form.Section title="Security">
        <SecurityFields />
      </Form.Section>
      <Form.Section title="Headers and query parameters">
        <PlatformForm.KeyValueEditor
          path={formPath.headers}
          resourceName="header"
          label="Headers"
          keyField="name"
        />
        <PlatformForm.KeyValueEditor
          path={formPath.query}
          resourceName="parameter"
          label="Query parameters"
          keyField="parameter"
        />
      </Form.Section>
      <Form.Section title="Messages">
        <Form.NumericField
          path={formPath.maxMessageSize}
          label="Max size"
          padHelpText={false}
          inputProps={MAX_MESSAGE_SIZE_INPUT_PROPS}
        />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

const TITLE = "WebSocket server";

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

export const NETWORK: Device.Network = {
  key: INTEGRATION_KEY,
  name: "WebSocket",
  title: TITLE,
  description: "Read and write ICD messages on a WebSocket connection.",
  icon: <Icon.Network />,
  make: MAKE,
  location: { shape: "address", hiddenSchemes: ["ws://", "wss://"] },
  Connect,
};
