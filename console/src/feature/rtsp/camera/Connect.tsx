// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rtsp } from "@synnaxlabs/client";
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

const AUTH_ITEMS = (
  <>
    <Select.Item itemKey="none">None</Select.Item>
    <Select.Item itemKey="username">Username</Select.Item>
  </>
);

const ConnectionFields = (): ReactElement => {
  const { set } = Form.useContext();
  const name = Form.useFieldValue(formPath.name) || TITLE;
  const rack = Form.useFieldValue(formPath.rack);
  const transport = Form.useFieldValue(formPath.transport.type);
  const auth = Form.useFieldValue(formPath.auth.type);
  const handleAuth = (type: rtsp.camera.AuthType) =>
    set(
      formPath.auth,
      type === "none" ? { type } : { type, username: "", password: "" },
    );
  return (
    <>
      <Form.Section title="Connection">
        <Address.Field
          path={formPath.address}
          defaultPort={transport === "tls" ? TLS_PORT : PLAINTEXT_PORT}
        />
        <Device.RackField integration={PREFIX} />
      </Form.Section>
      <Form.Section title="Security">
        <TLS.TransportField path={formPath.transport} rack={rack} name={name} />
        <Input.Item label="Authentication" padHelpText={false}>
          <Select.Simple<rtsp.camera.AuthType>
            value={auth}
            onChange={handleAuth}
            resourceName="authentication"
          >
            {AUTH_ITEMS}
          </Select.Simple>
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
      </Form.Section>
    </>
  );
};

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: PREFIX,
  name: "RTSP",
  initialValues: ZERO_FORM_VALUES,
  beforeValidate,
});

/** The connect form of an RTSP camera. Closes with the key of the camera. */
const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <Device.ConnectForm
      fullHeight={FULL_HEIGHT}
      {...result}
      icon={<Icon.Video />}
      header={HEADER}
      namePlaceholder="Camera name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <ConnectionFields />
    </Device.ConnectForm>
  );
};

/** The height with every choice shown, in pixels. */
const FULL_HEIGHT = 569;

const HEADER = ["Device", "Connect", TITLE];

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
