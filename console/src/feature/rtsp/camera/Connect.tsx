// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rtsp, type Synnax, TimeSpan } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  type FormValues,
  type RetrieveQuery,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/rtsp/camera/queries";
import { SCANNER } from "@/feature/rtsp/camera/scan";
import { PREFIX } from "@/feature/rtsp/types";
import { Address } from "@/platform/address";
import { Device } from "@/platform/device";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";

const TITLE = "RTSP camera";

const PLAINTEXT_PORT = 554;

const TLS_PORT = 322;

const credentials = deep.variant(formPath.auth, "type", "username");

const AddressField = (): ReactElement => {
  const transport = Form.useFieldValue(formPath.transport.type);
  return (
    <Address.Field
      path={formPath.address}
      defaultPort={transport === "tls" ? TLS_PORT : PLAINTEXT_PORT}
    />
  );
};

/** How the Driver logs in to the camera, and whether the connection is encrypted. */
const SecurityFields = (): ReactElement => {
  const { set } = Form.useContext();
  const name = Form.useFieldValue(formPath.name) || TITLE;
  const rack = Form.useFieldValue(formPath.rack);
  const auth = Form.useFieldValue(formPath.auth.type);
  const handleAuth = (type: rtsp.camera.AuthType) =>
    set(formPath.auth, type === "none" ? { type } : { type, username: "" });
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Buttons<rtsp.camera.AuthType> value={auth} onChange={handleAuth}>
          <Select.Item<rtsp.camera.AuthType> itemKey="none">None</Select.Item>
          <Select.Item<rtsp.camera.AuthType> itemKey="username">Username</Select.Item>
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
      <TLS.EncryptionField path={formPath.transport} rack={rack} name={name} />
    </>
  );
};

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

// The Core gives the test at most 10 s.
const TEST_TIMEOUT = TimeSpan.seconds(12);

const test = async (
  client: Synnax,
  { key: _, handle: __, status: ___, ...camera }: FormValues,
): Promise<void> => {
  const { rack, auth, transport } = camera;
  await Device.testConnection(
    client,
    { type: SCANNER.scanType, rack },
    {
      timeout: TEST_TIMEOUT,
      args: { camera },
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
  integration: PREFIX,
  name: "RTSP",
  initialValues: ZERO_FORM_VALUES,
  beforeValidate,
  test,
});

/** The connect form of an RTSP camera. Closes with the key of the camera. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      fullHeight={FULL_HEIGHT}
      {...result}
      icon={<Icon.Video />}
      title={TITLE}
      namePlaceholder="Camera name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={PREFIX} />
        <AddressField />
      </Form.Section>
      <Form.Section title="Security">
        <SecurityFields />
      </Form.Section>
    </Device.ConnectForm>
  );
};

/** The height with every choice shown, in pixels. */
const FULL_HEIGHT = 612;

export const useConnectModal = Device.createConnectModal(Connect, PREFIX);

export const NETWORK: Device.Network = {
  key: PREFIX,
  name: "RTSP",
  title: TITLE,
  description: "Watch and record video from an IP camera.",
  icon: <Icon.Video />,
  make: "rtsp",
  scanType: SCANNER.scanType,
  location: { shape: "address", hiddenSchemes: ["rtsp://", "rtsps://"] },
  Connect,
};
