// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  formPath,
  type formSchema,
  INITIAL_VALUES,
  useForm,
} from "@/feature/udp/socket/form";
import { INTEGRATION_KEY } from "@/feature/udp/socket/types";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const remotePath = formPath.remote;
const shownRemote = deep.present(remotePath);

const ZERO_REMOTE = { host: "", port: 0 };

/** Turns the remote on and off. A socket with no remote only receives. */
const RemoteFields = () => {
  const { set, remove } = Form.useContext();
  const value = Form.useFieldValue(remotePath, { optional: true });
  const handleChange = (on: boolean) => {
    if (on) set(remotePath, ZERO_REMOTE);
    else remove(remotePath);
  };
  return (
    <>
      <Input.Item label="Remote address" padHelpText={false}>
        <Input.Checkbox value={value != null} onChange={handleChange} />
      </Input.Item>
      {value != null && (
        <Flex.Box x>
          <Form.TextField
            path={shownRemote.host}
            label="Host"
            padHelpText={false}
            required
            grow
            inputProps={HOST_INPUT_PROPS}
          />
          <Form.Field<number>
            path={shownRemote.port}
            label="Port"
            padHelpText={false}
            emptiable
          >
            {(p) => <Address.PortInput {...p} emptyValue={0} />}
          </Form.Field>
        </Flex.Box>
      )}
    </>
  );
};

/** The connect form of a typed UDP socket. Closes with the key of the socket. */
export const Connect = ({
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
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const rackKey = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "UDP",
    rack: rackKey,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Network />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Local">
              <Flex.Box x>
                <Form.TextField
                  path={formPath.localAddress}
                  label="Address"
                  padHelpText={false}
                  grow
                  inputProps={LOCAL_ADDRESS_INPUT_PROPS}
                />
                <Form.Field<number>
                  path={formPath.localPort}
                  label="Port"
                  padHelpText={false}
                >
                  {(p) => <Address.PortInput {...p} emptyValue={0} placeholder="Any" />}
                </Form.Field>
              </Flex.Box>
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Remote">
              <RemoteFields />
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

const HEADER = ["Device", "Connect", "UDP device"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Device name",
  "aria-label": "Name",
  autoFocus: true,
} as const;

const LOCAL_ADDRESS_INPUT_PROPS = { placeholder: "All interfaces" } as const;

const HOST_INPUT_PROPS = { placeholder: "192.168.1.20" } as const;
