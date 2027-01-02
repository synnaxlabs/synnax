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
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Credential } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { Address } from "@/platform/address";
import { Code } from "@/platform/code";
import { Core } from "@/platform/core";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

/** What the caller may do with the user's invite. */
interface Grants {
  /** Creating an invite for a user with none. */
  create: boolean;
  /** Replacing a live invite with a new one. */
  replace: boolean;
  /** Revoking a live invite. */
  revoke: boolean;
}

interface LiveProps {
  subject: resource.ID;
  grants: Grants;
  createStatus: status.Variant;
  changing: boolean;
  onCreate: () => void;
  onReplace: () => void;
  onRevoke: (key: string) => void;
}

const Live = ({
  subject,
  grants,
  createStatus,
  changing,
  onCreate,
  onReplace,
  onRevoke,
}: LiveProps): ReactElement => {
  const invites = Credential.OIDC.Invite.useResult({ subject });
  const live = invites.data?.at(0);
  // An expired invite stays stored and hidden, and a new one writes over it, so the
  // Core may ask for either action when no live invite shows.
  const canCreate = live == null ? grants.create && grants.replace : grants.replace;
  return (
    <>
      {invites.variant === "error" && (
        <Text.Text status="error">{invites.status.message}</Text.Text>
      )}
      {live != null && (
        <Flex.Box x align="center" justify="between">
          <Text.Text level="small" color={9}>
            {`Invite expires ${live.expiry.toString("dateTime", "local")}`}
          </Text.Text>
          {grants.revoke && (
            <Button.Button
              variant="text"
              disabled={changing}
              onClick={() => onRevoke(live.key)}
            >
              Revoke
            </Button.Button>
          )}
        </Flex.Box>
      )}
      {invites.variant !== "loading" && canCreate && (
        <Button.Button
          variant="outlined"
          full="x"
          justify="center"
          status={status.keepVariants(createStatus, "loading")}
          disabled={changing}
          onClick={live == null ? onCreate : onReplace}
        >
          {live == null ? "Create invite" : "Replace invite"}
        </Button.Button>
      )}
    </>
  );
};

// Why a Core can give no link, or null when it can.
const noLinkReason = (
  core: Session.Core.Core,
  passwordAccepted: boolean,
): string | null => {
  const localOnly = Address.localOnlyReason(core.host);
  if (localOnly != null) return `${localOnly}, so share the code.`;
  // A browser logs in through a provider only over HTTPS.
  if (core.insecure && !passwordAccepted)
    return "A link needs a Core with TLS or password login, so share the code.";
  // No browser offers ML-KEM-1024.
  if (core.cnsa2) return "A browser can't reach a CNSA 2.0 Core, so share the code.";
  return null;
};

interface IssuedProps {
  core?: Session.Core.Core;
  token: string;
  // Over HTTP, a browser redeems an invite only with a password.
  passwordAccepted: boolean;
}

// Shows a new invite once: a link when the Core can give one, else the code.
const Issued = ({ core, token, passwordAccepted }: IssuedProps): ReactElement => {
  const reason = core == null ? null : noLinkReason(core, passwordAccepted);
  if (core == null || reason != null)
    return (
      <Flex.Box y gap="tiny">
        <Text.Text level="small" status="warning">
          Copy this invite code now. You won't see it again.
        </Text.Text>
        <Code.Snippet label="Invite code" code={[[token]]} plain />
        {reason != null && (
          <Text.Text level="small" color={9}>
            {reason}
          </Text.Text>
        )}
      </Flex.Box>
    );
  return (
    <Flex.Box y gap="small">
      <Text.Text level="small" status="warning">
        Copy this invite now. You won't see it again.
      </Text.Text>
      <Button.Copy
        text={Core.createInviteLink(core, token)}
        variant="filled"
        full="x"
        justify="center"
        tooltip="Copy invite link"
      >
        Copy invite link
      </Button.Copy>
      <Flex.Box x align="center" justify="between">
        <Text.Text level="small" color={9}>
          The desktop Console needs the code.
        </Text.Text>
        <Button.Copy
          text={token}
          variant="text"
          size="small"
          tooltip="Copy invite code"
        >
          Copy code
        </Button.Copy>
      </Flex.Box>
    </Flex.Box>
  );
};

export interface InviteProps {
  /** The user to invite. */
  subject: resource.ID;
  /** Receives the result of a change, or null when a new one starts. */
  onMessage: (message: string | null) => void;
  /** Receives whether a new code shows. The modal stays open while one does. */
  onIssuedChange: (issued: boolean) => void;
  /** Whether to create an invite at once, for a user registered to be invited. */
  createOnMount?: boolean;
}

interface CodesProps extends InviteProps {
  grants: Grants;
}

/**
 * Lets the caller create and revoke the one-time code that a person redeems to log in
 * as the user, through a provider or a new password. The Core replaces a user's live
 * invite with each new one. Renders nothing for a caller who may not change invites.
 */
export const Invite = ({ subject, ...rest }: InviteProps): ReactElement | null => {
  const grants: Grants = {
    create: Access.useCreateGranted(subject),
    replace: Access.useUpdateGranted(subject),
    revoke: Access.useDeleteGranted(subject),
  };
  if (!grants.create && !grants.replace && !grants.revoke) return null;
  return (
    <Flex.Box y>
      <Text.Text level="h5">Invite</Text.Text>
      <Codes subject={subject} grants={grants} {...rest} />
    </Flex.Box>
  );
};

const Codes = ({
  subject,
  grants,
  onMessage,
  onIssuedChange,
  createOnMount = false,
}: CodesProps): ReactElement => {
  const query = { subject };
  const invalidate = Credential.OIDC.Invite.useInvalidate();
  const refresh = Credential.OIDC.Invite.useRefresh();
  const core = Session.Core.useSelectSelected();
  const { password: passwordAccepted } = Core.useAcceptedMethods(core);
  const [token, setToken] = useState<string | null>(null);
  // This read has no live updates, so a change made here fetches it again.
  const handleChange = (message: string) => {
    refresh(query);
    onMessage(message);
  };
  const create = Credential.OIDC.Invite.useCreate({
    afterSuccess: ({ data }) => {
      setToken(data.token);
      handleChange("Successfully created invite");
    },
  });
  const revoke = Credential.OIDC.Invite.useRevoke({
    afterSuccess: () => {
      setToken(null);
      handleChange("Successfully revoked invite");
    },
  });
  // Closing by accident would lose the only copy of the code.
  const issued = token != null;
  Modals.useBusy(create.variant === "loading" || issued);
  useEffect(() => {
    if (!issued) return;
    onIssuedChange(true);
    return () => onIssuedChange(false);
  }, [issued]);
  const handleCreate = () => {
    onMessage(null);
    create.update(subject.key);
  };
  const createdRef = useRef(false);
  useEffect(() => {
    if (!createOnMount || createdRef.current) return;
    createdRef.current = true;
    handleCreate();
  }, []);
  const confirm = Modals.useConfirm();
  const handleReplace = async (): Promise<void> => {
    const confirmed = await confirm({
      message: "Are you sure you want to replace this invite?",
      description:
        "The link and the code of the current invite stop working. Send the person the new one.",
      confirm: { variant: "error", label: "Replace" },
      title: "Invite.Replace",
    });
    if (confirmed === true) handleCreate();
  };
  const handleRevoke = async (key: string): Promise<void> => {
    const confirmed = await confirm({
      message: "Are you sure you want to revoke this invite?",
      description:
        "Its link and its code stop working, so the person cannot log in with them.",
      confirm: { variant: "error", label: "Revoke" },
      title: "Invite.Revoke",
    });
    if (confirmed !== true) return;
    onMessage(null);
    revoke.update(key);
  };
  // Drop the answer on unmount so the next mount shows changes made elsewhere.
  useEffect(() => () => invalidate(query), []);
  return (
    <Flex.Box y gap="small">
      <Live
        subject={subject}
        grants={grants}
        createStatus={create.variant}
        changing={create.variant === "loading" || revoke.variant === "loading"}
        onCreate={handleCreate}
        onReplace={() => void handleReplace()}
        onRevoke={(key) => void handleRevoke(key)}
      />
      {token != null && (
        <Issued core={core} token={token} passwordAccepted={passwordAccepted} />
      )}
    </Flex.Box>
  );
};
