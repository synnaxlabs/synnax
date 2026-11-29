// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/device/Connect.css";

import { TimeSpan } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { deep, Density } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ByteOrderOption } from "@/feature/modbus/device/ByteOrder";
import { MENU_PROPS, TRIGGER_PROPS } from "@/feature/modbus/device/Option";
import {
  BYTE_ORDERS,
  type ByteOrder,
  byteOrderOf,
  INTEGRATION_KEY,
  swapsOf,
  type Transport,
} from "@/feature/modbus/device/types";
import {
  BaudRateField,
  ParityField,
  SelectTransport,
  SelectWriteCodes,
  StopBitsField,
} from "@/feature/modbus/device/useConnectModal";
import {
  formPath as path,
  type formSchema,
  INITIAL_CONNECTIONS,
  INITIAL_VALUES,
  useForm,
} from "@/feature/modbus/server/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";
import { Rack } from "@/platform/rack";

const connectionPath = path.connection;
const tcp = deep.variant(connectionPath, "transport", "tcp");
const serial = deep.variant(connectionPath, "transport", "rtu");
const policyPath = path.requestPolicy;

/** The connect form of a typed Modbus server. Closes with the key of the server. */
export const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: Device.ConnectProps): ReactElement => {
  const {
    form,
    save,
    status: stat,
    variant,
  } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...INITIAL_VALUES, rack: defaultRack ?? 0 },
    afterSave: ({ get }) => close(get(path.key).value),
  });
  const rackKey = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "Modbus",
    rack: rackKey,
  });
  const transport = Form.useFieldValue(connectionPath.transport, { ctx: form });

  // The transports share no address fields, so a switch starts the address over.
  const renderTransport = ({ value, onChange }: Input.Control<Transport>) => {
    const handleChange = (next: Transport) => {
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
    return <SelectTransport value={value} onChange={handleChange} />;
  };

  return (
    <Device.ConnectFrame className={CSS.B("modbus-connect")}>
      <Modal.Header icon={<Icon.Logo.Modbus />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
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
                    <BaudRateField path={serial.baudRate} />
                  </Flex.Box>
                  <Flex.Box x>
                    <ParityField path={serial.parity} />
                    <StopBitsField path={serial.stopBits} />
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
              <Device.RackField integration={INTEGRATION_KEY} />
            </Form.Section>
          </Form.Sections>
          <Form.Sections className={SECTIONS_CLASS}>
            <Form.Section title="Timing">
              <Flex.Box x>
                <Form.TimeSpanField
                  path={connectionPath.timeout}
                  label="Timeout"
                  unit={TimeSpan.NANOSECOND}
                  bounds={TIMEOUT_BOUNDS}
                  padHelpText={false}
                />
                <Form.NumericField
                  path={connectionPath.retries}
                  label="Retries"
                  padHelpText={false}
                  inputProps={RETRIES_INPUT_PROPS}
                />
                <Form.TimeSpanField
                  path={policyPath.delay}
                  label="Request delay"
                  unit={TimeSpan.NANOSECOND}
                  bounds={DELAY_BOUNDS}
                  padHelpText={false}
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
                  {(props) => <SelectWriteCodes {...props} />}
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
      <Device.ConnectFooter
        reason={reason}
        variant={variant}
        message={stat.description}
        onConnect={() => save()}
        onCancel={() => close()}
        onBack={onBack}
      />
    </Device.ConnectFrame>
  );
};

export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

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

const TIMEOUT_BOUNDS = { lower: TimeSpan.MILLISECOND, upper: TimeSpan.MINUTE };

const RETRIES_INPUT_PROPS = { bounds: { lower: 0, upper: 10 }, integer: true } as const;

const DELAY_BOUNDS = { upper: TimeSpan.seconds(5) };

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

const Diagnostics = (): ReactElement => {
  const stats = Form.useFieldValue(path.status, { optional: true })?.details.stats;
  if (stats == null)
    return (
      <Status.Summary variant="info" level="small" message="No requests counted yet" />
    );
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
  const handleChange = (order: ByteOrder) => {
    const swaps = swapsOf(order);
    ctx.set(connectionPath.bytesSwapped, swaps.swapBytes);
    ctx.set(connectionPath.wordsSwapped, swaps.swapWords);
  };
  return (
    <Input.Item label="Byte order" padHelpText={false}>
      <Select.Simple<ByteOrder>
        value={byteOrderOf({ swapBytes, swapWords })}
        onChange={handleChange}
        allowNone={false}
        resourceName="byte order"
        triggerProps={TRIGGER_PROPS}
        dialogProps={MENU_PROPS}
      >
        {BYTE_ORDERS.map((order) => (
          <Select.Item<ByteOrder> key={order} itemKey={order}>
            <ByteOrderOption order={order} size={Density.BIT32.valueOf()} />
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};
