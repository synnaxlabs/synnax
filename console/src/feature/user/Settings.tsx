// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/user/Settings.css";

import { user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Synnax, User } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Picture } from "@/feature/user/Picture";
import { Core } from "@/platform/core";
import { Credential } from "@/platform/credential";
import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";
import { Settings } from "@/platform/settings";
import { Session } from "@/session";

// Any user may change their own password and link or unlink their own accounts.
const SignIn = ({ userKey }: { userKey: user.Key }): ReactElement | null => {
  const client = Synnax.use();
  const { password, oidc } = Core.useAcceptedMethods(client?.params);
  const [message, setMessage] = useState<string | null>(null);
  if (!password && !oidc) return null;
  const subject = user.resourceID(userKey);
  return (
    <Page.Card title="Sign-in">
      <Settings.Body>
        <Flex.Box y gap="large">
          {password && (
            <Flex.Box y>
              <Text.Text level="h5">Password</Text.Text>
              <Credential.Password.Form subject={subject} onMessage={setMessage} />
            </Flex.Box>
          )}
          {oidc && <Credential.OIDC.Section subject={subject} onMessage={setMessage} />}
        </Flex.Box>
        {message != null && <Status.Summary variant="success" message={message} />}
      </Settings.Body>
    </Page.Card>
  );
};

const Sessions = ({ userKey }: { userKey: user.Key }): ReactElement => {
  const [message, setMessage] = useState<string | null>(null);
  return (
    <Page.Card>
      <Settings.Body>
        <Credential.Session.Section
          subject={user.resourceID(userKey)}
          onMessage={setMessage}
        />
        {message != null && <Status.Summary variant="success" message={message} />}
      </Settings.Body>
    </Page.Card>
  );
};

interface NameProps {
  current: user.User;
}

// Only a user who can update users may rename themselves.
const Name = ({ current }: NameProps): ReactElement => {
  const canRename = Access.useUpdateGranted(user.resourceID(current.key));
  const { update: rename } = User.useRename();
  const handleRename = (value: string): void => {
    const name = value.trim();
    if (name !== current.name) rename({ key: current.key, name });
  };
  return (
    <Settings.Entry label="Name" description="Other users see this name.">
      {canRename ? (
        <Input.Text
          aria-label="Name"
          value={current.name}
          onChange={handleRename}
          onlyChangeOnBlur
          resetOnBlurIfEmpty
          className={CSS.BE("user-settings", "name")}
        />
      ) : (
        <Text.Text color={10}>{current.name}</Text.Text>
      )}
    </Settings.Entry>
  );
};

const Logout = (): ReactElement => {
  const logOut = Core.useLogOut();
  return (
    <Settings.Entry label="Log out" description="End your session on this Core.">
      <Button.Button variant="outlined" status="error" onClick={logOut}>
        <Icon.Logout />
        Log out
      </Button.Button>
    </Settings.Entry>
  );
};

/**
 * The logged-in user's picture, name, username, password, provider accounts, sessions,
 * and Log out.
 */
export const ProfileSettings = (): ReactElement | null => {
  const { data: current } = User.useResult({});
  const core = Session.Core.useSelectSelected();
  if (current == null) return null;
  return (
    <>
      <Page.Card>
        <Picture current={current} />
        <Name current={current} />
        {core != null && core.username !== "" && (
          <Settings.Entry label="Username" description="You log in with it.">
            <Text.Text color={10}>{core.username}</Text.Text>
          </Settings.Entry>
        )}
        {!Session.Runtime.CORE_EMBEDDED && <Logout />}
      </Page.Card>
      <SignIn userKey={current.key} />
      {!Session.Runtime.CORE_EMBEDDED && <Sessions userKey={current.key} />}
    </>
  );
};

/** The logged-in user's API keys. */
export const KeySettings = (): ReactElement | null => {
  const { data: key } = User.useResultKey({});
  if (key == null) return null;
  return <Credential.APIKey.Table subject={user.resourceID(key)} />;
};
