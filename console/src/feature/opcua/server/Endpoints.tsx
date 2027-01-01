// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  opcua,
  type rack,
  status,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  type Endpoint,
  endpointsResponseZ,
  GET_ENDPOINTS_COMMAND_TYPE,
  SCAN_TYPE,
} from "@/feature/opcua/device/scan";
import { SECURITY_POLICY_NAMES } from "@/feature/opcua/device/SelectSecurityPolicy";
import { commandTimeout } from "@/feature/opcua/server/command";
import type { FormValues } from "@/feature/opcua/server/form";
import { Device } from "@/platform/device";

const path = deep.path<FormValues>();

type Mode = opcua.server.Security["mode"];

/** The mode of each security mode that a server names, with its name. */
const MODES: Record<string, { mode: Mode; name: string }> = {
  None: { mode: "none", name: "None" },
  Sign: { mode: "sign", name: "Sign" },
  SignAndEncrypt: { mode: "sign_and_encrypt", name: "Sign and encrypt" },
};

const NO_POLICY = "None";

const LOGIN_NAMES: Record<string, string> = {
  anonymous: "Anonymous",
  username: "Username",
  certificate: "Certificate",
  issued_token: "Issued token",
};

/** One security mode and policy that the server offers. */
interface Option {
  key: string;
  mode: string;
  policy: string;
  logins: string[];
  level: number;
}

const optionKey = (mode: string, policy: string): string => `${mode}/${policy}`;

/**
 * Merges the endpoints that share a mode and policy, since servers list each one for
 * every address they listen on, and sorts them most secure first.
 */
const toOptions = (endpoints: Endpoint[]): Option[] => {
  const options = new Map<string, Option>();
  for (const {
    securityMode,
    securityPolicy,
    userTokenTypes,
    securityLevel,
  } of endpoints) {
    const key = optionKey(securityMode, securityPolicy);
    const existing = options.get(key);
    if (existing == null) {
      options.set(key, {
        key,
        mode: securityMode,
        policy: securityPolicy,
        logins: [...userTokenTypes],
        level: securityLevel,
      });
      continue;
    }
    existing.level = Math.max(existing.level, securityLevel);
    for (const login of userTokenTypes)
      if (!existing.logins.includes(login)) existing.logins.push(login);
  }
  return [...options.values()].sort((a, b) => b.level - a.level);
};

/**
 * @returns the security of the option, with the secured settings of prev, or null when
 * the form cannot hold the option.
 */
const toSecurity = (
  prev: opcua.server.Security,
  { mode, policy }: Option,
): opcua.server.Security | null => {
  const next = MODES[mode]?.mode;
  if (next == null) return null;
  if (next === "none") return policy === NO_POLICY ? { mode: next } : null;
  const parsed = opcua.server.securityPolicyZ.safeParse(policy);
  if (!parsed.success) return null;
  if (prev.mode === "none")
    return { mode: next, policy: parsed.data, serverTrust: { type: "first_use" } };
  const { clientCertificate, serverTrust } = prev;
  return { mode: next, policy: parsed.data, clientCertificate, serverTrust };
};

/** @returns the key of the option that security selects. */
const securityKey = (security: opcua.server.Security): string => {
  const mode = Object.entries(MODES).find(([, m]) => m.mode === security.mode)?.[0];
  const policy = security.mode === "none" ? NO_POLICY : security.policy;
  return optionKey(mode ?? security.mode, policy);
};

const optionName = (option: Option, supported: boolean): string => {
  const modeName = MODES[option.mode]?.name ?? option.mode;
  if (!supported) return `${modeName}, ${option.policy} (not supported)`;
  if (option.policy === NO_POLICY) return modeName;
  return `${modeName}, ${SECURITY_POLICY_NAMES[opcua.server.securityPolicyZ.parse(option.policy)]}`;
};

type Result =
  | { variant: "success"; options: Option[] }
  | { variant: "error"; status: status.Status };

/** Asks the Driver on the rack for the endpoints of the server at connection. */
const findEndpoints = async (
  client: Client | null,
  rack: rack.Key,
  connection: opcua.server.Connection,
): Promise<Result> => {
  if (client == null) throw new DisconnectedError();
  const res = await Device.sendScanCommand(
    client,
    { type: SCAN_TYPE, rack },
    {
      type: GET_ENDPOINTS_COMMAND_TYPE,
      timeout: commandTimeout(connection),
      args: { serverConnection: connection },
    },
  );
  if (res.variant === "error") return { variant: "error", status: res };
  const { endpoints } = endpointsResponseZ.parse(res.details?.data);
  return { variant: "success", options: toOptions(endpoints) };
};

type State = { rack: rack.Key; endpoint: string } & (Result | { variant: "loading" });

export interface EndpointsProps {
  /** Sets the security of the endpoint that the user selects. */
  onSelect: (security: opcua.server.Security) => void;
}

/**
 * Asks the server for its endpoints through the Driver on the rack of the form, and
 * sets the security mode and policy to the endpoint the user selects.
 */
export const Endpoints = ({ onSelect }: EndpointsProps): ReactElement => {
  const client = Synnax.use();
  const [state, setState] = useState<State | null>(null);
  const { get } = Form.useContext();
  const rack = Form.useFieldValue(path.rack);
  const endpoint = Form.useFieldValue(path.connection.endpoint);
  const security = Form.useFieldValue(path.connection.security);
  const handleFind = async () => {
    setState({ rack, endpoint, variant: "loading" });
    const connection = get(path.connection).value;
    let next: State;
    try {
      next = { rack, endpoint, ...(await findEndpoints(client, rack, connection)) };
    } catch (error) {
      next = {
        rack,
        endpoint,
        variant: "error",
        status: status.fromException(error, "Failed to get endpoints"),
      };
    }
    setState(next);
  };
  const current = state?.rack === rack && state.endpoint === endpoint ? state : null;
  const options = current?.variant === "success" ? current.options : null;
  const handleChange = (key: string | null) => {
    const option = options?.find((o) => o.key === key);
    if (option == null) return;
    const next = toSecurity(security, option);
    if (next != null) onSelect(next);
  };
  return (
    <Flex.Box y gap="small">
      <Flex.Box x gap="small" align="center">
        {options != null && options.length > 0 && (
          <Select.Simple<string>
            resourceName="endpoint"
            variant="floating"
            allowNone
            value={securityKey(security)}
            onChange={handleChange}
          >
            {options.map((option) => {
              const supported = toSecurity(security, option) != null;
              const name = optionName(option, supported);
              return (
                <Select.Item
                  key={option.key}
                  itemKey={option.key}
                  textValue={name}
                  justify="between"
                  disabled={!supported}
                >
                  <Text.Text>{name}</Text.Text>
                  <Text.Text level="small" color={9}>
                    {option.logins
                      .map((login) => LOGIN_NAMES[login] ?? login)
                      .join(", ")}
                  </Text.Text>
                </Select.Item>
              );
            })}
          </Select.Simple>
        )}
        <Button.Button
          size="small"
          variant="text"
          disabled={rack === 0 || endpoint === ""}
          status={current?.variant === "loading" ? "loading" : undefined}
          onClick={() => void handleFind()}
        >
          <Icon.Search />
          Find endpoints
        </Button.Button>
      </Flex.Box>
      {current?.variant === "error" && <Status.Summary status={current.status} />}
      {options?.length === 0 && (
        <Input.HelpText>The server lists no endpoints</Input.HelpText>
      )}
    </Flex.Box>
  );
};
