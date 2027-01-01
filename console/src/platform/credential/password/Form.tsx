// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/credential/password/Form.css";

import {
  type auth,
  InvalidCredentialsError,
  RepeatedUsernameError,
  type resource,
  status,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Credential, Synnax, User } from "@synnaxlabs/pluto";
import { type ReactElement, type SubmitEvent, useEffect, useId, useState } from "react";

import { Core } from "@/platform/core";
import { findProblem, RULE } from "@/platform/credential/password/rule";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

/** Receives the result of a change, or null once the user types again. */
export type MessageHandler = (message: string | null) => void;

interface FieldError {
  /** The error that the field shows, if any. */
  message: string | undefined;
  setMessage: (message?: string) => void;
  /** Shows the refusals that the field owns, and leaves the rest to a notification. */
  showError: (error: unknown) => boolean;
}

const useFieldError = (
  matches: (error: unknown) => boolean,
  refusal: string,
): FieldError => {
  const [message, setMessage] = useState<string>();
  const showError = (error: unknown): boolean => {
    if (!matches(error)) return false;
    setMessage(refusal);
    return true;
  };
  return { message, setMessage, showError };
};

const useUsernameError = (): FieldError =>
  useFieldError(
    (error) => RepeatedUsernameError.matches(error),
    "Username is already taken",
  );

interface PasswordHelpProps {
  id: string;
  problem?: string;
}

const PasswordHelp = ({ id, problem }: PasswordHelpProps): ReactElement => (
  <Input.HelpText id={id} variant={problem == null ? undefined : "error"}>
    {problem ?? RULE}
  </Input.HelpText>
);

interface AccountProps {
  username: string;
}

// Names the account of a form with no username field, so a password manager saves the
// new password under it and not over another login of the viewer.
const Account = ({ username }: AccountProps): ReactElement => (
  <input name="username" autoComplete="username" value={username} readOnly hidden />
);

interface CreateFormProps {
  subject: resource.ID;
  onCreate: () => void;
  onMessage: MessageHandler;
}

const CreateForm = ({
  subject,
  onCreate,
  onMessage,
}: CreateFormProps): ReactElement => {
  const helpID = useId();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const usernameError = useUsernameError();
  const create = Credential.Password.useCreate({
    showError: usernameError.showError,
    afterSuccess: () => {
      onMessage("Successfully created password");
      onCreate();
    },
  });
  const problem = findProblem(password);
  Modals.useBusy(create.variant === "loading");
  const handleUsername = (value: string) => {
    setUsername(value);
    usernameError.setMessage();
    onMessage(null);
  };
  const handlePassword = (value: string) => {
    setPassword(value);
    onMessage(null);
  };
  const handleSubmit = (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    create.update({ subject, username, password });
  };
  return (
    <Flex.Box el="form" y onSubmit={handleSubmit}>
      <Input.Item
        label="Username"
        required
        padHelpText
        helpText={usernameError.message}
        status={usernameError.message == null ? undefined : "error"}
      >
        <Input.Text
          value={username}
          onChange={handleUsername}
          name="username"
          autoComplete="username"
          full="x"
        />
      </Input.Item>
      <Flex.Box x wrap justify="end" align="end">
        <Input.Item
          label="Password"
          required
          status={problem == null ? undefined : "error"}
          className={CSS.BE("credential", "password")}
        >
          <Input.Text
            value={password}
            onChange={handlePassword}
            type="password"
            name="password"
            autoComplete="new-password"
            status={problem == null ? undefined : "error"}
            aria-describedby={helpID}
          />
        </Input.Item>
        <Button.Button
          type="submit"
          className={CSS.BE("credential", "action")}
          variant="filled"
          status={status.keepVariants(create.variant, "loading")}
          disabled={username === "" || password === "" || problem != null}
        >
          Create password
        </Button.Button>
      </Flex.Box>
      <PasswordHelp id={helpID} problem={problem} />
    </Flex.Box>
  );
};

interface RenameFormProps {
  passwordKey: auth.password.Key;
  /** The username that the Core has. */
  saved: string;
  /** Whether the password is the logged-in user's. */
  own: boolean;
  onRename: (username: string) => void;
  onMessage: MessageHandler;
}

const RenameForm = ({
  passwordKey,
  saved,
  own,
  onRename,
  onMessage,
}: RenameFormProps): ReactElement => {
  const helpID = useId();
  const [username, setUsername] = useState(saved);
  const usernameError = useUsernameError();
  const setCoreUsername = Core.useSetUsername();
  const rename = Credential.Password.useRename({
    showError: usernameError.showError,
    afterSuccess: () => {
      onRename(username);
      if (own) setCoreUsername(username);
      onMessage("Successfully changed username");
    },
  });
  Modals.useBusy(rename.variant === "loading");
  const handleUsername = (value: string) => {
    setUsername(value);
    usernameError.setMessage();
    onMessage(null);
  };
  return (
    <Flex.Box y>
      <Flex.Box x wrap justify="end" align="end">
        <Input.Item
          label="Username"
          required
          status={usernameError.message == null ? undefined : "error"}
          className={CSS.BE("credential", "password")}
        >
          <Input.Text
            value={username}
            onChange={handleUsername}
            status={usernameError.message == null ? undefined : "error"}
            aria-describedby={helpID}
          />
        </Input.Item>
        <Button.Button
          className={CSS.BE("credential", "action")}
          variant="filled"
          status={status.keepVariants(rename.variant, "loading")}
          disabled={username === "" || username === saved}
          onClick={() => rename.update({ key: passwordKey, username })}
        >
          Set username
        </Button.Button>
      </Flex.Box>
      <Input.HelpText id={helpID} variant="error">
        {usernameError.message}
      </Input.HelpText>
    </Flex.Box>
  );
};

interface SetFormProps {
  subject: resource.ID;
  username: string;
  onMessage: MessageHandler;
}

/**
 * Sets the subject's password. The logged-in user must give the current password to
 * change their own.
 */
const SetForm = ({ subject, username, onMessage }: SetFormProps): ReactElement => {
  const helpID = useId();
  const { data: currentKey } = User.useResultKey({});
  const own = currentKey === subject.key;
  const [password, setPassword] = useState("");
  const [currentPassword, setCurrentPassword] = useState("");
  const dispatch = Session.useDispatch();
  const core = Session.Core.useSelectSelected();
  const client = Synnax.use();
  const refreshSessions = Credential.Session.useRefresh();
  // A login that fails during the change throws the same error, but ends the session.
  const currentError = useFieldError(
    (error) =>
      own &&
      InvalidCredentialsError.matches(error) &&
      client?.auth.authenticated === true,
    "Current password is wrong",
  );
  const set = Credential.Password.useSet({
    showError: currentError.showError,
    afterSuccess: () => {
      // a client built later from the record, as after a Core switch, logs in with it
      if (own && core != null && core.password !== "")
        dispatch(Session.Core.set({ ...core, password }));
      // the change ends sessions, and the session list has no live updates
      refreshSessions({ subject });
      setPassword("");
      setCurrentPassword("");
      onMessage("Successfully changed password");
    },
  });
  const problem = findProblem(password);
  Modals.useBusy(set.variant === "loading");
  const handleCurrentPassword = (value: string) => {
    setCurrentPassword(value);
    currentError.setMessage();
    onMessage(null);
  };
  const handlePassword = (value: string) => {
    setPassword(value);
    onMessage(null);
  };
  const handleSubmit = (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!own) return set.update({ subject, password });
    if (currentPassword === "")
      return currentError.setMessage("Current password is required");
    set.update({ password, currentPassword });
  };
  return (
    <Flex.Box el="form" y onSubmit={handleSubmit}>
      <Account username={username} />
      {own && (
        <Input.Item
          label="Current password"
          required
          padHelpText
          helpText={currentError.message}
          status={currentError.message == null ? undefined : "error"}
        >
          <Input.Text
            value={currentPassword}
            onChange={handleCurrentPassword}
            type="password"
            name="current-password"
            autoComplete="current-password"
            full="x"
          />
        </Input.Item>
      )}
      <Flex.Box x wrap justify="end" align="end">
        <Input.Item
          label="New password"
          required
          status={problem == null ? undefined : "error"}
          className={CSS.BE("credential", "password")}
        >
          <Input.Text
            value={password}
            onChange={handlePassword}
            type="password"
            name="new-password"
            autoComplete="new-password"
            status={problem == null ? undefined : "error"}
            aria-describedby={helpID}
          />
        </Input.Item>
        <Button.Button
          type="submit"
          className={CSS.BE("credential", "action")}
          variant="filled"
          status={status.keepVariants(set.variant, "loading")}
          disabled={password === "" || problem != null}
        >
          Set password
        </Button.Button>
      </Flex.Box>
      <PasswordHelp id={helpID} problem={problem} />
    </Flex.Box>
  );
};

interface PasswordsProps {
  subject: resource.ID;
  onCreate: () => void;
  onMessage: MessageHandler;
}

const Passwords = ({
  subject,
  onCreate,
  onMessage,
}: PasswordsProps): ReactElement | null => {
  const passwords = Credential.Password.useResult({ subject });
  const { data: currentKey } = User.useResultKey({});
  const own = currentKey === subject.key;
  // A rename needs update on the user, even for the user's own password.
  const canRename = Access.useUpdateGranted(subject);
  // The read has no live updates, so a rename made here keeps its username.
  const [renamed, setRenamed] = useState<string>();
  if (passwords.variant === "error")
    return <Text.Text status="error">{passwords.status.message}</Text.Text>;
  if (passwords.data == null) return null;
  if (passwords.data.length === 0)
    return <CreateForm subject={subject} onCreate={onCreate} onMessage={onMessage} />;
  const [{ key, username: stored }] = passwords.data;
  const username = renamed ?? stored;
  return (
    <>
      {canRename && (
        <RenameForm
          passwordKey={key}
          saved={username}
          own={own}
          onRename={setRenamed}
          onMessage={onMessage}
        />
      )}
      <SetForm subject={subject} username={username} onMessage={onMessage} />
    </>
  );
};

export interface FormProps {
  /** The user whose password to create or change. */
  subject: resource.ID;
  onMessage: MessageHandler;
}

/**
 * Creates a password for a subject that has none. Otherwise sets the password, and
 * changes the username when the viewer may update the subject.
 */
export const Form = ({ subject, onMessage }: FormProps): ReactElement => {
  const query = { subject };
  const invalidate = Credential.Password.useInvalidate();
  const refresh = Credential.Password.useRefresh();
  // This read has no live updates, so a change made here fetches it again.
  const handleCreate = () => refresh(query);
  // Drop the answer on unmount so the next mount shows changes made elsewhere.
  useEffect(() => () => invalidate(query), []);
  return (
    <Flex.Box y>
      <Passwords subject={subject} onCreate={handleCreate} onMessage={onMessage} />
    </Flex.Box>
  );
};
