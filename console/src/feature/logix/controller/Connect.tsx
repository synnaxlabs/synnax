// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import type { Flux } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  type RetrieveQuery,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/logix/controller/queries";
import { SCANNER, testConnection } from "@/feature/logix/controller/scan";
import { Address } from "@/platform/address";
import { Device as PlatformDevice } from "@/platform/device";

/** The name a rack lists in its integrations when it connects to Logix controllers. */
const INTEGRATION_KEY = rack.integrationZ.enum.logix;

const NAME = "Allen-Bradley";

const TITLE = "Allen-Bradley controller";

// Matches the port that the Driver takes for an absent one.
const DEFAULT_PORT = 44818;

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
  set(formPath.path, get(formPath.path).value.replace(/\s/g, ""));
};

/** Saves the controller only when the Driver on its rack reaches it. */
const beforeSave = async ({
  client,
  get,
}: Flux.FormBeforeSaveParams<RetrieveQuery, typeof formSchema>): Promise<boolean> => {
  await testConnection(client, {
    rack: get(formPath.rack).value,
    address: get(formPath.address).value,
    path: get(formPath.path).value,
  });
  return true;
};

const useConnectForm = PlatformDevice.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: NAME,
  initialValues: ZERO_FORM_VALUES,
  beforeValidate,
});

/** The connect form of a Logix controller. Closes with the key of the controller. */
const Connect = (props: PlatformDevice.ConnectProps): ReactElement => {
  const { form, save, status, variant, reason } = useConnectForm({
    ...props,
    beforeSave,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.Rockwell />}>{HEADER}</Modal.Header>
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
              <Address.Field path={formPath.address} defaultPort={DEFAULT_PORT} />
              <Form.TextField
                path={formPath.path}
                label="Path"
                helpText="1,0 is slot 0 of the backplane. The slot is the second number."
              />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <PlatformDevice.ConnectFooter
        reason={reason}
        variant={variant}
        message={status.description}
        onConnect={() => save()}
        onCancel={() => props.close()}
        onBack={props.onBack}
      />
    </PlatformDevice.ConnectFrame>
  );
};

const HEADER = ["Device", "Connect", TITLE];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  autoFocus: true,
  placeholder: "Controller name",
  "aria-label": "Name",
} as const;

/** Opens the connect form of a new Logix controller, or of the one with the key. */
export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: NAME,
  title: TITLE,
  description: "Read and write the tags of ControlLogix and CompactLogix controllers.",
  icon: <Icon.Logo.Rockwell />,
  make: "logix",
  scanType: SCANNER.scanType,
  location: { shape: "address" },
  Connect,
};
