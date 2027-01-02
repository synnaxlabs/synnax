// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type resource, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Credential, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Password } from "@/platform/credential/password";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface ResetProps {
  /** The user whose credentials to reset. */
  subject: resource.ID;
  onMessage: (message: string | null) => void;
}

/**
 * Replaces every credential of another user after a confirm. It renders nothing for the
 * logged-in user, and for a caller who may not update and delete the subject.
 */
export const Reset = ({ subject, onMessage }: ResetProps): ReactElement | null => {
  const client = Synnax.use();
  const own = client?.auth.subject?.key === subject.key;
  const canUpdate = Access.useUpdateGranted(subject);
  const canDelete = Access.useDeleteGranted(subject);
  const { data: passwords } = Credential.Password.useResult({ subject });
  const refreshKeys = Credential.APIKey.useRefresh();
  const refreshLinks = Credential.OIDC.useRefresh();
  const refreshInvites = Credential.OIDC.Invite.useRefresh();
  const refreshSessions = Credential.Session.useRefresh();
  const refreshPasswords = Credential.Password.useRefresh();
  const [password, setPassword] = useState("");
  const confirm = Modals.useConfirm();
  const reset = Credential.useReset({
    beforeUpdate: async () =>
      (await confirm({
        message: "Reset the sign-in of this user?",
        description:
          "This deletes their API keys, provider links, and invite, and ends every " +
          "session. A script or a Driver that uses one of the keys stops.",
        confirm: { variant: "error", label: "Reset" },
        title: "Reset sign-in",
        icon: <Icon.Lock />,
      })) === true,
    afterSuccess: () => {
      setPassword("");
      refreshKeys({ subject });
      refreshLinks({ subject });
      refreshInvites({ subject });
      refreshSessions({ subject });
      onMessage("Successfully reset sign-in");
    },
    // The Core refuses the reset when the user got or lost a password since this read.
    afterFailure: () => refreshPasswords({ subject }),
  });
  Modals.useBusy(reset.variant === "loading");
  if (client == null || own || !canUpdate || !canDelete || passwords == null)
    return null;
  const hasPassword = passwords.length > 0;
  const problem = Password.findProblem(password);
  const handlePassword = (value: string) => {
    setPassword(value);
    onMessage(null);
  };
  return (
    <Flex.Box y>
      <Text.Text level="h5">Reset sign-in</Text.Text>
      <Text.Text level="small" color={9}>
        {hasPassword
          ? "Sets a new password, deletes the API keys, provider links, and invite, and ends every session."
          : "Deletes the API keys, provider links, and invite, and ends every session. The user then needs a new invite to log in."}
      </Text.Text>
      <Flex.Box x wrap justify="end" align="end">
        {hasPassword && (
          <Input.Item
            label="Password after the reset"
            required
            showHelpText={false}
            helpText={problem}
            status={problem == null ? undefined : "error"}
            className={CSS.BE("credential", "password")}
          >
            <Input.Text value={password} onChange={handlePassword} type="password" />
          </Input.Item>
        )}
        <Button.Button
          className={CSS.BE("credential", "action")}
          variant="outlined"
          status={status.keepVariants(reset.variant, "loading") ?? "error"}
          disabled={hasPassword && (password === "" || problem != null)}
          onClick={() => {
            onMessage(null);
            reset.update({
              user: subject.key,
              password: hasPassword ? password : undefined,
            });
          }}
        >
          Reset sign-in
        </Button.Button>
      </Flex.Box>
      {hasPassword && (
        <Input.HelpText variant={problem == null ? undefined : "error"}>
          {problem ?? Password.RULE}
        </Input.HelpText>
      )}
    </Flex.Box>
  );
};
