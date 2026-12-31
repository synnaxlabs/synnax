// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus, status, TimeSpan } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import type { Flux } from "@synnaxlabs/pluto";
import { deep, Density, strings } from "@synnaxlabs/x";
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
import { Address } from "@/platform/address";
import { Device as PlatformDevice } from "@/platform/device";
import { Serial } from "@/platform/serial";

const TITLE = "Modbus server";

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

const useConnectForm = PlatformDevice.createUseConnectForm({
  useForm,
  integration: Device.INTEGRATION_KEY,
  name: "Modbus",
  initialValues: INITIAL_VALUES,
});

const TransportField = (): ReactElement => {
  const { get, set } = Form.useContext();
  const transport = Form.useFieldValue(connectionPath.transport);
  // The transports share no address fields, so a switch starts the address over.
  const handleChange = (next: Device.Transport) => {
    const { bytesSwapped, wordsSwapped, timeout, retries } = get(connectionPath).value;
    set(connectionPath, {
      ...INITIAL_CONNECTIONS[next],
      bytesSwapped,
      wordsSwapped,
      timeout,
      retries,
    });
  };
  return (
    <Input.Item label="Transport" padHelpText={false}>
      <Device.SelectTransport value={transport} onChange={handleChange} />
    </Input.Item>
  );
};

/** The sections that place the server and describe its line. */
const ConnectionSections = (): ReactElement => {
  const transport = Form.useFieldValue(connectionPath.transport);
  return (
    <>
      <Form.Section title="Connection">
        <PlatformDevice.RackField integration={Device.INTEGRATION_KEY} />
        <TransportField />
        {transport === "tcp" ? (
          <Address.Field path={tcp.address} defaultPort={DEFAULT_TCP_PORT} />
        ) : (
          <Serial.PortField path={serial.serialPort} label="Serial port" />
        )}
        <Form.NumericField
          path={connectionPath.unitID}
          label="Unit ID"
          padHelpText={false}
          inputProps={UNIT_ID_INPUT_PROPS[transport]}
        />
        <ByteOrderField />
      </Form.Section>
      {transport === "rtu" && (
        <Form.Section title="Line">
          <Form.Pair>
            <Device.BaudRateField path={serial.baudRate} />
          </Form.Pair>
          <Form.Pair>
            <Device.ParityField path={serial.parity} />
            <Device.StopBitsField path={serial.stopBits} />
          </Form.Pair>
        </Form.Section>
      )}
    </>
  );
};

const TIMING_PATHS = [connectionPath.timeout, connectionPath.retries, policyPath.delay];

const summarizeTiming: Form.OptionalSectionProps["summarize"] = (get) => {
  const { timeout, retries } = get(connectionPath).value;
  const delay = new TimeSpan(get(policyPath.delay).value);
  return [
    `${new TimeSpan(timeout).toString()} timeout`,
    strings.count(retries, "retry", "retries"),
    `${delay.isZero ? "no" : delay.toString()} delay`,
  ].join(", ");
};

const REQUEST_PATHS = [
  policyPath.maxReadRegisters,
  policyPath.maxGap,
  policyPath.writeFunction,
  policyPath.maskWriteSupported,
];

const summarizeRequests: Form.OptionalSectionProps["summarize"] = (get) => {
  const { maxReadRegisters, maxGap, writeFunction, maskWriteSupported } =
    get(policyPath).value;
  const parts = [
    `${maxReadRegisters} registers`,
    `gaps up to ${maxGap}`,
    `${writeFunction} writes`,
  ];
  if (maskWriteSupported) parts.push("mask writes");
  return parts.join(", ");
};

const Connect = (props: PlatformDevice.ConnectProps): ReactElement => {
  const result = useConnectForm({ ...props, beforeSave: testConnection });
  return (
    <PlatformDevice.ConnectForm
      fullHeight={PlatformDevice.CONNECT_FULL_HEIGHT}
      {...result}
      icon={<Icon.Logo.Modbus />}
      title={TITLE}
      namePlaceholder="Server name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <ConnectionSections />
      {props.deviceKey != null && (
        <Form.Section title="Diagnostics">
          <Diagnostics />
        </Form.Section>
      )}
      <Form.OptionalSection
        title="Timing"
        paths={TIMING_PATHS}
        summarize={summarizeTiming}
        defaults={INITIAL_VALUES}
      >
        <Form.Pair>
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
        </Form.Pair>
        <SpanField path={policyPath.delay} label="Request delay" check={checkDelay} />
      </Form.OptionalSection>
      <Form.OptionalSection
        title="Requests"
        paths={REQUEST_PATHS}
        summarize={summarizeRequests}
        defaults={INITIAL_VALUES}
      >
        <Form.Pair>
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
        </Form.Pair>
        <Form.Field
          path={policyPath.writeFunction}
          label="Write codes"
          padHelpText={false}
        >
          {(p) => <Device.SelectWriteCodes {...p} />}
        </Form.Field>
        <Form.CheckboxField
          path={policyPath.maskWriteSupported}
          label="Mask write (FC22)"
          padHelpText={false}
        />
      </Form.OptionalSection>
    </PlatformDevice.ConnectForm>
  );
};

export const NETWORK: PlatformDevice.Network = {
  key: Device.INTEGRATION_KEY,
  name: "Modbus",
  title: TITLE,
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

// Matches DEFAULT_TCP_PORT in the Driver, which an absent port takes.
const DEFAULT_TCP_PORT = 502;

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
    {(p) => (
      <Input.TimeSpan
        {...p}
        inline
        unit={TimeSpan.MILLISECOND}
        precision={TimeSpan.NANOSECOND}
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
      <Form.Halves>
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
      </Form.Halves>
    </Input.Item>
  );
};
