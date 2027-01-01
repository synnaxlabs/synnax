// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http, rack } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Secret } from "@/platform/secret";

type AuthType = http.auth.AuthType;

const ZERO_AUTHS: Record<AuthType, http.auth.Auth> = {
  none: { type: "none" },
  basic: { type: "basic", username: "" },
  digest: { type: "digest", username: "" },
  bearer: { type: "bearer", token: "" },
  api_key_header: { type: "api_key_header", key: "", header: "" },
  api_key_query_param: { type: "api_key_query_param", key: "", parameter: "" },
};

/** @returns the login of the next type, with the fields that it shares with auth. */
const changeType = (auth: http.auth.Auth, next: AuthType): http.auth.Auth => {
  if ("username" in auth && (next === "basic" || next === "digest"))
    return { ...auth, type: next };
  const zero = ZERO_AUTHS[next];
  return "key" in auth && "key" in zero ? { ...zero, key: auth.key } : zero;
};

export interface AuthenticationFieldProps {
  /** The path to the login in the form values. */
  path: deep.Path<http.auth.Auth>;
  /** The rack of the device. The secret fields list only this rack's files. */
  rack: rack.Key;
  /** The name of the device. A created secret's name starts with it. */
  name: string;
  /** Whether the server can use a Digest login. */
  allowDigest?: boolean;
}

/**
 * How the Driver logs in to an HTTP server, with the fields of that login under it. A
 * login with a username may have no password.
 */
export const AuthenticationField = ({
  path,
  rack,
  name,
  allowDigest = false,
}: AuthenticationFieldProps): ReactElement => {
  const { get, set } = Form.useContext();
  const type = Form.useFieldValue(path.type);
  const login = deep.variant(path, "type", type === "digest" ? "digest" : "basic");
  const bearer = deep.variant(path, "type", "bearer");
  const header = deep.variant(path, "type", "api_key_header");
  const query = deep.variant(path, "type", "api_key_query_param");
  const secretProps = { rack, padHelpText: false, allowNone: false };
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Buttons<AuthType>
          value={type}
          onChange={(next: AuthType) => set(path, changeType(get(path).value, next))}
        >
          <Select.Item<AuthType> itemKey="none">None</Select.Item>
          <Select.Item<AuthType> itemKey="basic">Username</Select.Item>
          {allowDigest && (
            <Select.Item<AuthType> itemKey="digest">Username (Digest)</Select.Item>
          )}
          <Select.Item<AuthType> itemKey="bearer">Bearer token</Select.Item>
          <Select.Item<AuthType> itemKey="api_key_header">API key</Select.Item>
          <Select.Item<AuthType> itemKey="api_key_query_param">
            API key (query)
          </Select.Item>
        </Select.Buttons>
      </Input.Item>
      {(type === "basic" || type === "digest") && (
        <Secret.LoginField
          username={login.username}
          password={login.password}
          name={name}
          rack={rack}
          allowNone
        />
      )}
      {type === "bearer" && (
        <Secret.Field
          path={bearer.token}
          label="Token"
          defaultName={`${name} token`}
          {...secretProps}
        />
      )}
      {(type === "api_key_header" || type === "api_key_query_param") && (
        <Form.Field<string>
          path={type === "api_key_header" ? header.header : query.parameter}
          label={type === "api_key_header" ? "Header" : "Parameter"}
          padHelpText={false}
          emptiable
        >
          {({ value, onChange }) => (
            <Form.Halves>
              <Input.Text value={value} onChange={onChange} />
              <Secret.Field
                path={type === "api_key_header" ? header.key : query.key}
                label="API key"
                defaultName={`${name} API key`}
                {...secretProps}
              />
            </Form.Halves>
          )}
        </Form.Field>
      )}
    </>
  );
};
