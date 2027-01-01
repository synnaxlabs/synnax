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
import { deep } from "@synnaxlabs/x";
import { type ClipboardEvent, type ReactElement, useState } from "react";

import { formPath, INITIAL_VALUES, toSocket, useForm } from "@/feature/udp/socket/form";
import { INTEGRATION_KEY, SCAN_TYPE } from "@/feature/udp/socket/types";
import { Address } from "@/platform/address";
import { Device } from "@/platform/device";

const remotePath = formPath.remote;
const shownRemote = deep.present(remotePath);

const ZERO_REMOTE = { host: "", port: 0 };

/** Where the socket sends. With no address, it only receives. */
const RemoteFields = (): ReactElement => {
  const { set, remove } = Form.useContext();
  const { host, port } =
    Form.useFieldValue(remotePath, { optional: true }) ?? ZERO_REMOTE;
  const hostStatus = Form.useFieldState(shownRemote.host, { optional: true })?.status;
  const portStatus = Form.useFieldState(shownRemote.port, { optional: true })?.status;
  Form.useStatusDisplay(shownRemote.host);
  Form.useStatusDisplay(shownRemote.port);
  // The port of a cleared address, which comes back with the next address.
  const [clearedPort, setClearedPort] = useState(0);
  const handleHostChange = (next: string) => {
    if (next.trim() === "") {
      setClearedPort(port);
      return remove(remotePath);
    }
    const cleared = host === "" && port === 0;
    set(remotePath, { host: next, port: cleared ? clearedPort : port });
  };
  const handlePortChange = (next: number) =>
    host === "" && next === 0
      ? remove(remotePath)
      : set(remotePath, { host, port: next });
  const handlePaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const pasted = Address.splitPaste(e);
    if (pasted == null) return;
    const { host, port = 0 } = pasted.address;
    set(remotePath, { host, port });
  };
  return (
    <Flex.Box x>
      <Input.Item
        label="Send to"
        padHelpText={false}
        status={hostStatus?.variant}
        helpText={hostStatus?.message}
      >
        <Input.Text
          value={host}
          onChange={handleHostChange}
          onPaste={handlePaste}
          placeholder="Receive only"
        />
      </Input.Item>
      <Input.Item
        label="Port"
        padHelpText={false}
        status={portStatus?.variant}
        helpText={portStatus?.message}
      >
        <Address.PortInput value={port} onChange={handlePortChange} any />
      </Input.Item>
    </Flex.Box>
  );
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "UDP",
  initialValues: INITIAL_VALUES,
  test: async (client, values) =>
    await Device.testDevice(client, SCAN_TYPE, {
      key: values.key,
      ...toSocket(values),
    }),
});

/** The connect form of a typed UDP socket. Closes with the key of the socket. */
export const Connect = (props: Device.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  const handlePaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const pasted = Address.splitPaste(e);
    if (pasted == null) return;
    const { host, port = 0 } = pasted.address;
    result.form.set(formPath.localAddress, host);
    result.form.set(formPath.localPort, port);
  };
  return (
    <Device.ConnectForm
      {...result}
      icon={<Icon.Network />}
      title="UDP device"
      namePlaceholder="Device name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <Flex.Box x>
          <Form.TextField
            path={formPath.localAddress}
            label="Listen on"
            padHelpText={false}
            grow
            inputProps={{ placeholder: "All interfaces", onPaste: handlePaste }}
          />
          <Form.Field<number>
            path={formPath.localPort}
            label="Port"
            padHelpText={false}
          >
            {(p) => <Address.PortInput {...p} any placeholder="Any" />}
          </Form.Field>
        </Flex.Box>
        <RemoteFields />
      </Form.Section>
    </Device.ConnectForm>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);
