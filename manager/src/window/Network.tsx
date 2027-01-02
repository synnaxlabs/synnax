// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Message } from "@/window/Card";
import { type FormProps, Note, Section } from "@/window/Field";

const PORTS = { lower: 1, upper: 65535 };

interface ColumnProps extends PropsWithChildren {
  label: string;
  grow?: boolean;
}

/** A field with its label above it, beside the fields that belong to it. */
const Column = ({ label, grow, children }: ColumnProps): ReactElement => (
  <Flex.Box y gap="small" grow={grow} className={CSS.BE("settings", "column")}>
    <Text.Text level="small" color={9}>
      {label}
    </Text.Text>
    {children}
  </Flex.Box>
);

const useNetworks = (): Core.Network[] => {
  const { readNetworks } = Native.useBridge();
  const [networks, setNetworks] = useState<Core.Network[]>([]);
  useEffect(() => {
    let ended = false;
    readNetworks()
      .then((next) => {
        if (!ended) setNetworks(next);
      })
      .catch(console.error);
    return () => {
      ended = true;
    };
  }, [readNetworks]);
  return networks;
};

interface NetworksProps {
  used?: string;
  value: string;
  onChange: (networks: string) => void;
}

const Networks = ({ used, value, onChange }: NetworksProps): ReactElement => {
  const networks = useNetworks();
  // The computer can be off the network that the Core uses, such as without its cable.
  const missing = [...new Set([used, value])].filter(
    (network): network is string =>
      network?.includes("/") === true && networks.every((n) => n.network !== network),
  );
  return (
    <Select.Simple<string>
      resourceName="network"
      searchHidden
      allowNone={false}
      value={value}
      onChange={onChange}
    >
      <Select.Item itemKey="none">This computer only</Select.Item>
      <Select.Item itemKey="all">All networks</Select.Item>
      {networks.map(({ network, name, address }) => (
        <Select.Item key={network} itemKey={network} textValue={name} label={name}>
          {name}
          <Text.Text
            el="span"
            level="small"
            color={9}
            className={CSS.BE("settings", "address")}
          >
            {address}
          </Text.Text>
        </Select.Item>
      ))}
      {missing.map((network) => (
        <Select.Item key={network} itemKey={network}>
          {network}
        </Select.Item>
      ))}
    </Select.Simple>
  );
};

const describeAccess = (
  used: Core.Settings,
  { networks, encryption }: Core.Settings,
): string | undefined => {
  if (used.networks === networks) return undefined;
  if (networks === "none")
    return "Consoles, scripts, and Drivers on other computers lose their connection.";
  if (used.networks !== "none")
    return networks === "all"
      ? undefined
      : "Computers on other networks lose their connection.";
  return encryption
    ? "Other computers need an Enterprise license and the certificate code."
    : "Other computers need an Enterprise license.";
};

/** Who can connect to the Core, and how. */
export const Network = ({ used, value, onChange }: FormProps): ReactElement => {
  const { condition, state } = Native.useCore();
  const { networks, port, encryption } = value;
  if (networks == null || port == null || encryption == null)
    return (
      <Section title="Network">
        <Message color={9}>
          The settings file has several addresses or networks. Change them in the file.
        </Message>
      </Section>
    );
  const cause = condition === "failed" ? state?.cause : undefined;
  const taken = cause?.type === "port_in_use" && cause.port === port;
  const blocked = Core.isPortBlocked(value);
  const shared = networks !== "none";
  return (
    <Section title="Network">
      <Flex.Box y gap="medium" className={CSS.BE("settings", "network")}>
        <Flex.Box x gap="medium">
          <Column label="Connections from" grow>
            <Networks
              used={used.networks}
              value={networks}
              onChange={(networks: string) => onChange({ networks })}
            />
          </Column>
          <Column label="Port">
            <Input.Numeric
              aria-label="Port"
              className={CSS.BE("settings", "port")}
              value={port}
              onChange={(port) => onChange({ port })}
              bounds={PORTS}
              integer
              showDragHandle={false}
              autoFocus={taken}
            />
          </Column>
          <Column label="Security">
            <Select.Simple<string>
              resourceName="security"
              searchHidden
              allowNone={false}
              value={encryption ? "tls" : "none"}
              onChange={(security: string) =>
                onChange({ encryption: security === "tls" })
              }
              className={CSS.BE("settings", "security")}
            >
              <Select.Item itemKey="none">None</Select.Item>
              <Select.Item itemKey="tls">TLS</Select.Item>
            </Select.Simple>
          </Column>
        </Flex.Box>
        <Note>{describeAccess(used, value)}</Note>
        {taken && <Note status="error">{`Another program uses port ${port}.`}</Note>}
        {blocked && (
          <Note status="error">
            {`Web browsers block port ${port}, so the Console can't connect to it.`}
          </Note>
        )}
        {port !== used.port && !blocked && (
          <Note>{`Every Console, script, and Driver must then use port ${port}.`}</Note>
        )}
        {shared && !encryption && (
          <Note status="warning">
            Without TLS, anyone on the network can read the passwords and the data.
          </Note>
        )}
        {shared && encryption && used.encryption === false && (
          <Note>Other computers must then trust the certificate of this Core.</Note>
        )}
      </Flex.Box>
    </Section>
  );
};
