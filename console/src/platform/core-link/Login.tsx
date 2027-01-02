// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { Core } from "@/platform/core";
import {
  type LoginType,
  type Values,
  ZERO_LOGINS,
} from "@/platform/core-link/connection";
import { Secret } from "@/platform/secret";
import type { Session } from "@/session";

const path = deep.path<Pick<Values, "login">>();
const passwordPath = deep.variant(path.login, "type", "password");

const PASSWORD_INPUT_PROPS: Partial<Input.TextProps> = { type: "password" };

/** Whether this Console holds a login for a Core that it knows. */
export const useHasSavedLogin = (known?: Session.Core.Core): boolean => {
  const [saved, setSaved] = useState<Session.Core.Core>();
  useEffect(() => {
    if (known == null) return;
    let stale = false;
    Core.retrieveSavedParams(known).then(
      (params) => {
        if (!stale) setSaved(params == null ? undefined : known);
      },
      (e: unknown) => {
        console.error("failed to read the saved login of a Core", e);
      },
    );
    return () => {
      stale = true;
    };
  }, [known]);
  return known != null && saved === known;
};

export interface LoginFieldsProps {
  /** Whether this Console holds a login for the other Core. */
  isSaved: boolean;
  /** Whether an API key will do. The caller shows its field. */
  takesKey?: boolean;
}

/** The choice of a login to another Core, in a form that holds it under `login`. */
export const LoginFields = ({
  isSaved,
  takesKey = false,
}: LoginFieldsProps): ReactElement => {
  const { get, set } = Form.useContext();
  const type = Form.useFieldValue(path.login.type);
  const [picked, setPicked] = useState(false);
  useEffect(() => {
    if (isSaved) {
      // A login that the person typed stays.
      if (!picked && deep.equal(get(path.login).value, ZERO_LOGINS.password))
        set(path.login, ZERO_LOGINS.saved);
    } else if (type === "saved") set(path.login, ZERO_LOGINS.password);
  }, [isSaved, picked, type, get, set]);
  const handleType = (next: LoginType) => {
    setPicked(true);
    if (next !== type) set(path.login, ZERO_LOGINS[next]);
  };
  return (
    <>
      {(isSaved || takesKey) && (
        <Input.Item label="Log in with" padHelpText={false}>
          <Select.Buttons<LoginType> value={type} onChange={handleType}>
            {isSaved && <Select.Item itemKey="saved">This login</Select.Item>}
            <Select.Item itemKey="password">Password</Select.Item>
            {takesKey && <Select.Item itemKey="api_key">API key</Select.Item>}
          </Select.Buttons>
        </Input.Item>
      )}
      {type === "password" && (
        <Secret.LoginRow username={passwordPath.username}>
          <Form.TextField
            path={passwordPath.password}
            padHelpText={false}
            inputProps={PASSWORD_INPUT_PROPS}
          />
        </Secret.LoginRow>
      )}
    </>
  );
};
