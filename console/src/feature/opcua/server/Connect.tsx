// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua, status, TimeSpan } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Access, type Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";

import { NETWORK as DEVICE_NETWORK } from "@/feature/opcua/device/network";
import { TEST_CONNECTION_COMMAND_TYPE } from "@/feature/opcua/device/scan";
import { sendScanCommand } from "@/feature/opcua/device/scanCommand";
import { INTEGRATION_KEY } from "@/feature/opcua/device/types";
import {
  type FormQuery,
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/opcua/server/form";
import { Analytics } from "@/platform/analytics";
import { Command } from "@/platform/command";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const path = deep.path<FormValues>();

type FormParams = Flux.FormBeforeSaveParams<FormQuery, typeof formSchema>;

const MARGIN = TimeSpan.seconds(2);

/** The Driver may wait the client timeout once to connect and once for the request. */
const commandTimeout = ({ clientTimeout }: opcua.server.Connection): TimeSpan =>
  new TimeSpan(clientTimeout).mult(2).add(MARGIN);

/** The connect form of a typed OPC UA server. */
const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps) => {
  const { capture } = Analytics.use();
  const testConnection = async ({ client, get }: FormParams): Promise<boolean> => {
    const connection = get(path.connection).value;
    const rack = get(path.rack).value;
    const res = await sendScanCommand(client, rack, {
      type: TEST_CONNECTION_COMMAND_TYPE,
      timeout: commandTimeout(connection),
      args: { serverConnection: connection },
    });
    if (res.variant === "error") throw status.toError(res);
    if (
      get(path.rack).value !== rack ||
      !deep.equal(get(path.connection).value, connection)
    )
      throw new Error(
        "The connection changed during the test. Connect again to test it.",
      );
    return true;
  };

  const query: FormQuery | null = deviceKey == null ? null : { key: deviceKey };
  const {
    form,
    save,
    status: stat,
    variant,
  } = useForm({
    query,
    initialValues: { ...ZERO_FORM_VALUES, rack: defaultRack ?? 0 },
    beforeSave: testConnection,
    afterSave: ({ get }) => {
      if (deviceKey == null) capture("device_connected", { integration: "opcua" });
      close(get(path.key).value);
    },
  });
  const rack = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "OPC UA",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.OPCUA />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Form.TextField
                path={path.connection.endpoint}
                label="Endpoint"
                padHelpText={false}
                inputProps={ENDPOINT_INPUT_PROPS}
              />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
            <Form.Section title="Advanced">
              <Flex.Box x>
                <TimeoutField
                  path={path.connection.clientTimeout}
                  label="Request timeout"
                  lower={TimeSpan.milliseconds(100)}
                />
                <TimeoutField
                  path={path.connection.sessionTimeout}
                  label="Session timeout"
                  lower={TimeSpan.SECOND}
                />
                <TimeoutField
                  path={path.connection.secureChannelLifetime}
                  label="Channel lifetime"
                  lower={TimeSpan.SECOND}
                />
              </Flex.Box>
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

/** The connect form of a typed OPC UA server. */
export const NETWORK: PlatformDevice.Network = { ...DEVICE_NETWORK, Connect };

/** Opens the connect form of a new typed OPC UA server, or of the one with the key. */
export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

interface TimeoutFieldProps {
  path: deep.Target<number>;
  label: string;
  /** The shortest timeout that the Core accepts. */
  lower: TimeSpan;
}

/** Stores nanoseconds, and reads a number typed alone as seconds. */
const TimeoutField = ({ path: fieldPath, label, lower }: TimeoutFieldProps) => {
  const check = (span: TimeSpan): string | null =>
    span.lessThan(lower) ? `${label} must be ${lower.toString()} or more` : null;
  return (
    <Form.Field<number> path={fieldPath} label={label} padHelpText={false}>
      {({ value, onChange, ...rest }) => (
        <Input.TimeSpan
          {...rest}
          inline
          unit={TimeSpan.SECOND}
          precision={TimeSpan.NANOSECOND}
          value={value}
          onChange={onChange}
          check={check}
        />
      )}
    </Form.Field>
  );
};

const HEADER = ["Device", "Connect", "OPC UA server"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Server name",
  "aria-label": "Name",
} as const;

const ENDPOINT_INPUT_PROPS = {
  placeholder: "opc.tcp://localhost:4840",
  autoFocus: true,
} as const;

const ConnectCommand = Command.create({
  key: "opc_ua_connect_server",
  name: "Connect OPC UA server",
  icon: <Icon.Logo.OPCUA />,
  useOnSelect: useConnectModal,
  useVisible: () => Access.useCreateGranted(opcua.server.TYPE_RESOURCE_ID),
});

/** The palette commands of typed OPC UA servers. */
export const COMMANDS = [ConnectCommand];
