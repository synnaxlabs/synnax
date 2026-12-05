// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/device/Connect.css";

import { modbus, status, TimeSpan } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import type { Flux } from "@synnaxlabs/pluto";
import { deep, Density } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/modbus/device";
import {
  formPath,
  type formSchema,
  INITIAL_CONNECTIONS,
  INITIAL_VALUES,
  type RetrieveQuery,
  useForm,
} from "@/feature/modbus/server/queries";
import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";

const connectionPath = formPath.connection;
const tcp = deep.variant(connectionPath, "transport", "tcp");
const serial = deep.variant(connectionPath, "transport", "rtu");
const policyPath = formPath.requestPolicy;

// Matches PROBE_WAIT in the Driver: how long a probe waits for its turn on a connection
// that other units' requests keep busy.
const PROBE_WAIT = TimeSpan.seconds(10);

// The base covers the command round trip. Each attempt can spend one timeout to connect
// and one to wait for the reply.
const testConnectionTimeout = (
  { timeout, retries }: modbus.server.Connection,
  { delay }: modbus.server.RequestPolicy,
): TimeSpan =>
  TimeSpan.seconds(10)
    .add(PROBE_WAIT)
    .add(
      new TimeSpan(timeout)
        .mult(2)
        .add(delay)
        .mult(retries + 1),
    );

/** Saves the server only when the Driver on its rack reaches it. */
const testConnection = async ({
  client,
  get,
}: Flux.FormBeforeSaveParams<RetrieveQuery, typeof formSchema>): Promise<boolean> => {
  const scanTask = await client.tasks.retrieve({
    type: Device.SCAN_TYPE,
    rack: get(formPath.rack).value,
    one: true,
  });
  const connection = get(connectionPath).value;
  const requestPolicy = get(policyPath).value;
  const res = await scanTask.executeCommandSync({
    type: Device.TEST_CONNECTION_COMMAND_TYPE,
    timeout: testConnectionTimeout(connection, requestPolicy),
    args: { serverConnection: connection, requestPolicy },
  });
  if (res.variant === "error") throw status.toError(res);
  return true;
};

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
    beforeSave: testConnection,
    afterSave: ({ get }) => {
      if (deviceKey == null) capture("device_connected", { integration: "modbus" });
      close(get(formPath.key).value);
    },
  });
  const rackKey = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: Device.INTEGRATION_KEY,
    name: "Modbus",
    rack: rackKey,
  });
  const transport = Form.useFieldValue(connectionPath.transport, { ctx: form });

  // The transports share no address fields, so a switch starts the address over.
  const renderTransport = ({ value, onChange }: Input.Control<Device.Transport>) => {
    const handleChange = (next: Device.Transport) => {
      const { bytesSwapped, wordsSwapped, timeout, retries } =
        form.get(connectionPath).value;
      form.set(connectionPath, {
        ...INITIAL_CONNECTIONS[next],
        bytesSwapped,
        wordsSwapped,
        timeout,
        retries,
      });
      onChange(next);
    };
    return <Device.SelectTransport value={value} onChange={handleChange} />;
  };

  return (
    <PlatformDevice.ConnectFrame className={CSS.B("modbus-connect")}>
      <Modal.Header icon={<Icon.Logo.Modbus />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections className={SECTIONS_CLASS}>
            <Form.Section title="Connection">
              <Form.Field
                path={connectionPath.transport}
                label="Transport"
                padHelpText={false}
              >
                {renderTransport}
              </Form.Field>
              {transport === "tcp" ? (
                <Flex.Box x>
                  <Form.TextField
                    path={tcp.address.host}
                    label="Host"
                    padHelpText={false}
                    inputProps={HOST_INPUT_PROPS}
                  />
                  <Form.NumericField
                    path={tcp.address.port}
                    label="Port"
                    padHelpText={false}
                    inputProps={PORT_INPUT_PROPS}
                  />
                </Flex.Box>
              ) : (
                <>
                  <Flex.Box x>
                    <Form.TextField
                      path={serial.serialPort}
                      label="Serial port"
                      padHelpText={false}
                      inputProps={SERIAL_PORT_INPUT_PROPS}
                    />
                    <Device.BaudRateField path={serial.baudRate} />
                  </Flex.Box>
                  <Flex.Box x>
                    <Device.ParityField path={serial.parity} />
                    <Device.StopBitsField path={serial.stopBits} />
                  </Flex.Box>
                </>
              )}
              <Flex.Box x>
                <Form.NumericField
                  path={connectionPath.unitId}
                  label="Unit ID"
                  padHelpText={false}
                  inputProps={UNIT_ID_INPUT_PROPS[transport]}
                />
                <ByteOrderField />
              </Flex.Box>
              <PlatformDevice.RackField integration={Device.INTEGRATION_KEY} />
            </Form.Section>
          </Form.Sections>
          <Form.Sections className={SECTIONS_CLASS}>
            <Form.Section title="Timing">
              <Flex.Box x>
                <SpanField
                  path={connectionPath.timeout}
                  label="Timeout"
                  check={checkTimeout}
                />
                <Form.NumericField
                  path={connectionPath.retries}
                  label="Retries"
                  padHelpText={false}
                  inputProps={RETRIES_INPUT_PROPS}
                />
                <SpanField
                  path={policyPath.delay}
                  label="Request delay"
                  check={checkDelay}
                />
              </Flex.Box>
            </Form.Section>
            <Form.Section title="Requests">
              <Flex.Box x>
                <Form.NumericField
                  path={policyPath.maxReadRegisters}
                  label="Max registers"
                  padHelpText={false}
                  inputProps={MAX_REGISTERS_INPUT_PROPS}
                />
                <Form.NumericField
                  path={policyPath.maxGap}
                  label="Max gap"
                  padHelpText={false}
                  inputProps={MAX_GAP_INPUT_PROPS}
                />
              </Flex.Box>
              <Flex.Box x>
                <Form.Field
                  path={policyPath.writeFunction}
                  label="Write codes"
                  padHelpText={false}
                >
                  {(props) => <Device.SelectWriteCodes {...props} />}
                </Form.Field>
                <Form.CheckboxField
                  path={policyPath.maskWriteSupported}
                  label="Mask write (FC22)"
                  padHelpText={false}
                />
              </Flex.Box>
            </Form.Section>
            {deviceKey != null && (
              <Form.Section title="Diagnostics">
                <Diagnostics />
              </Form.Section>
            )}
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

export const NETWORK: PlatformDevice.Network = {
  key: Device.INTEGRATION_KEY,
  name: "Modbus",
  title: "Modbus server",
  description: "Read and write registers and coils over Modbus TCP or Modbus RTU.",
  icon: <Icon.Logo.Modbus />,
  make: Device.MAKE,
  scanType: Device.SCAN_TYPE,
  location: { shape: "address" },
  Connect,
};

/** Opens the connect form of a new Modbus server, or of the one with the key. */
export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  Device.INTEGRATION_KEY,
);

const HEADER = ["Device", "Connect", "Modbus server"];

const SECTIONS_CLASS = CSS.BE("modbus-connect", "sections");

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Server name",
  "aria-label": "Name",
} as const;

const HOST_INPUT_PROPS = { autoFocus: true, placeholder: "localhost" } as const;

const PORT_INPUT_PROPS = {
  bounds: { lower: 1, upper: 65535 },
  integer: true,
  showDragHandle: false,
} as const;

const SERIAL_PORT_INPUT_PROPS = {
  autoFocus: true,
  placeholder: "/dev/ttyUSB0",
} as const;

const UNIT_ID_INPUT_PROPS = {
  tcp: { bounds: { lower: 0, upper: 255 }, integer: true },
  rtu: { bounds: { lower: 1, upper: 247 }, integer: true },
} as const;

const checkTimeout = (span: TimeSpan): string | null => {
  if (span.lessThan(TimeSpan.MILLISECOND)) return "Timeout must be 1ms or more";
  if (span.greaterThan(TimeSpan.MINUTE)) return "Timeout must be 1min or less";
  return null;
};

const RETRIES_INPUT_PROPS = { bounds: { lower: 0, upper: 10 }, integer: true } as const;

const checkDelay = (span: TimeSpan): string | null =>
  span.greaterThan(TimeSpan.seconds(5)) ? "Request delay must be 5s or less" : null;

interface SpanFieldProps {
  path: deep.Target<number>;
  label: string;
  check: (span: TimeSpan) => string | null;
}

/** Stores nanoseconds, and reads a number typed alone as milliseconds. */
const SpanField = ({ path: spanPath, label, check }: SpanFieldProps): ReactElement => (
  <Form.Field<number> path={spanPath} label={label} padHelpText={false}>
    {({ value, onChange, ...p }) => (
      <Input.TimeSpan
        {...p}
        inline
        unit={TimeSpan.MILLISECOND}
        precision={TimeSpan.NANOSECOND}
        value={value}
        onChange={onChange}
        check={check}
      />
    )}
  </Form.Field>
);

const MAX_REGISTERS_INPUT_PROPS = {
  bounds: { lower: 1, upper: 125 },
  integer: true,
} as const;

const MAX_GAP_INPUT_PROPS = {
  bounds: { lower: 0, upper: 125 },
  integer: true,
} as const;

const formatResponse = (span: TimeSpan): string => `${span.milliseconds.toFixed(1)} ms`;

interface StatProps {
  name: string;
  value: string;
}

const Stat = ({ name, value }: StatProps): ReactElement => (
  <Description.Item>
    <Description.Label>{name}</Description.Label>
    <Description.Value>{value}</Description.Value>
  </Description.Item>
);

// The form store clones its values, which drops the TimeSpan prototype of the stats.
const Diagnostics = (): ReactElement => {
  const stored = Form.useFieldValue(formPath.status, { optional: true })?.details.stats;
  if (stored == null)
    return (
      <Status.Summary variant="info" level="small" message="No requests counted yet" />
    );
  const stats = modbus.server.statsZ.parse(stored);
  return (
    <Description.List level="small" justify="between">
      <Stat name="Requests" value={stats.requests.toString()} />
      <Stat name="Retries" value={stats.retries.toString()} />
      <Stat name="Timeouts" value={stats.timeouts.toString()} />
      <Stat name="Exceptions" value={stats.exceptions.toString()} />
      <Stat name="Last response" value={formatResponse(stats.lastResponse)} />
      <Stat name="Longest response" value={formatResponse(stats.maxResponse)} />
    </Description.List>
  );
};

// One select over the two stored swap settings.
const ByteOrderField = (): ReactElement => {
  const ctx = Form.useContext();
  const swapBytes = Form.useFieldValue(connectionPath.bytesSwapped);
  const swapWords = Form.useFieldValue(connectionPath.wordsSwapped);
  const handleChange = (order: Device.ByteOrder) => {
    const swaps = Device.swapsOf(order);
    ctx.set(connectionPath.bytesSwapped, swaps.swapBytes);
    ctx.set(connectionPath.wordsSwapped, swaps.swapWords);
  };
  return (
    <Input.Item label="Byte order" padHelpText={false}>
      <Select.Simple<Device.ByteOrder>
        value={Device.byteOrderOf({ swapBytes, swapWords })}
        onChange={handleChange}
        allowNone={false}
        resourceName="byte order"
        triggerProps={Device.TRIGGER_PROPS}
        dialogProps={Device.MENU_PROPS}
      >
        {Device.BYTE_ORDERS.map((order) => (
          <Select.Item<Device.ByteOrder> key={order} itemKey={order}>
            <Device.ByteOrderOption order={order} size={Density.BIT32.valueOf()} />
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};
