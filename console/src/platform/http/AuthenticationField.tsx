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

/**
 * The logins the field shows. A username and an API key are each one login sent in two
 * ways.
 */
type AuthKind = "none" | "basic" | "bearer" | "api_key";

type Method = "basic" | "digest";

type SendAs = "header" | "query_param";

const kindOf = (type: http.auth.AuthType): AuthKind => {
  switch (type) {
    case "api_key_header":
    case "api_key_query_param":
      return "api_key";
    case "digest":
      return "basic";
    default:
      return type;
  }
};

const ZERO_AUTHS: Record<AuthKind, http.auth.Auth> = {
  none: { type: "none" },
  basic: { type: "basic", username: "" },
  bearer: { type: "bearer", token: "" },
  api_key: { type: "api_key_header", key: "", header: "" },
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
  const kind = kindOf(type);
  const login = deep.variant(path, "type", type === "digest" ? "digest" : "basic");
  const bearer = deep.variant(path, "type", "bearer");
  const header = deep.variant(path, "type", "api_key_header");
  const query = deep.variant(path, "type", "api_key_query_param");
  const secretProps = { rack, padHelpText: false, allowNone: false };
  // Both API key variants hold a key, so a change of place keeps it.
  const handleSendAs = (sendAs: SendAs) => {
    const auth = get(path).value;
    const key = "key" in auth ? auth.key : "";
    set(
      path,
      sendAs === "header"
        ? { type: "api_key_header", key, header: "" }
        : { type: "api_key_query_param", key, parameter: "" },
    );
  };
  // Both username variants have the same fields, so a change of method keeps them.
  const handleMethod = (method: Method) => {
    const auth = get(path).value;
    if ("username" in auth) set(path, { ...auth, type: method });
  };
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Form.Halves>
          <Select.Buttons<AuthKind>
            value={kind}
            onChange={(next: AuthKind) => set(path, ZERO_AUTHS[next])}
          >
            <Select.Item<AuthKind> itemKey="none">None</Select.Item>
            <Select.Item<AuthKind> itemKey="basic">Username</Select.Item>
            <Select.Item<AuthKind> itemKey="bearer">Bearer token</Select.Item>
            <Select.Item<AuthKind> itemKey="api_key">API key</Select.Item>
          </Select.Buttons>
          {allowDigest && kind === "basic" && (
            <Input.Item label="Method" padHelpText={false}>
              <Select.Buttons<Method>
                value={type === "digest" ? "digest" : "basic"}
                onChange={handleMethod}
              >
                <Select.Item<Method> itemKey="basic">Basic</Select.Item>
                <Select.Item<Method> itemKey="digest">Digest</Select.Item>
              </Select.Buttons>
            </Input.Item>
          )}
        </Form.Halves>
      </Input.Item>
      {kind === "basic" && (
        <Secret.LoginField
          username={login.username}
          password={login.password}
          name={name}
          rack={rack}
          allowNone
        />
      )}
      {kind === "bearer" && (
        <Secret.Field
          path={bearer.token}
          label="Token"
          defaultName={`${name} token`}
          {...secretProps}
        />
      )}
      {kind === "api_key" && (
        <>
          <Secret.Field
            path={type === "api_key_header" ? header.key : query.key}
            label="API key"
            defaultName={`${name} API key`}
            {...secretProps}
          />
          <Input.Item label="Send in" padHelpText={false}>
            <Form.Halves>
              <Select.Buttons<SendAs>
                value={type === "api_key_header" ? "header" : "query_param"}
                onChange={handleSendAs}
              >
                <Select.Item<SendAs> itemKey="header">Header</Select.Item>
                <Select.Item<SendAs> itemKey="query_param">Query parameter</Select.Item>
              </Select.Buttons>
              {type === "api_key_header" ? (
                <Form.TextField path={header.header} label="Name" padHelpText={false} />
              ) : (
                <Form.TextField
                  path={query.parameter}
                  label="Name"
                  padHelpText={false}
                />
              )}
            </Form.Halves>
          </Input.Item>
        </>
      )}
    </>
  );
};
