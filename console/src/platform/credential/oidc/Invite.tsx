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
import { type ReactElement, useEffect, useState } from "react";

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
  onRevoke: (key: string) => void;
}

const Live = ({
  subject,
  grants,
  createStatus,
  changing,
  onCreate,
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
          onClick={onCreate}
        >
          {live == null ? "Create invite" : "Replace invite"}
        </Button.Button>
      )}
    </>
  );
};

interface CopyLinksProps {
  links: Core.InviteLinks;
  // Over HTTP, a browser redeems an invite only with a password.
  browserRedeems: boolean;
}

const CopyLinks = ({ links, browserRedeems }: CopyLinksProps): ReactElement => (
  <Flex.Box y gap="tiny">
    <Flex.Box x gap="small">
      {browserRedeems && (
        <Button.Copy text={links.browser} variant="text" size="small">
          Copy browser link
        </Button.Copy>
      )}
      {!Session.Runtime.LINKS_DISABLED && (
        <Button.Copy text={links.desktop} variant="text" size="small">
          Copy desktop link
        </Button.Copy>
      )}
    </Flex.Box>
    {!browserRedeems && (
      <Text.Text level="small" color={9}>
        A browser link needs a Core with TLS or password login.
      </Text.Text>
    )}
  </Flex.Box>
);

export interface InviteProps {
  /** The user to invite. */
  subject: resource.ID;
  /** Receives the result of a change, or null when a new one starts. */
  onMessage: (message: string | null) => void;
}

interface CodesProps extends InviteProps {
  grants: Grants;
}

/**
 * Lets the caller create and revoke the one-time code that a person redeems to log in
 * as the user, through a provider or a new password. The Core replaces a user's live
 * invite with each new one. Renders nothing for a caller who may not change invites.
 */
export const Invite = ({ subject, onMessage }: InviteProps): ReactElement | null => {
  const grants: Grants = {
    create: Access.useCreateGranted(subject),
    replace: Access.useUpdateGranted(subject),
    revoke: Access.useDeleteGranted(subject),
  };
  if (!grants.create && !grants.replace && !grants.revoke) return null;
  return (
    <Flex.Box y>
      <Text.Text level="h5">Invite</Text.Text>
      <Codes subject={subject} grants={grants} onMessage={onMessage} />
    </Flex.Box>
  );
};

const Codes = ({ subject, grants, onMessage }: CodesProps): ReactElement => {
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
  // Closing during a create would lose the only copy of the code.
  Modals.useBusy(create.variant === "loading");
  const handleCreate = () => {
    onMessage(null);
    create.update(subject.key);
  };
  const handleRevoke = (key: string) => {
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
        onRevoke={handleRevoke}
      />
      {token != null && (
        <Flex.Box y gap="tiny">
          <Text.Text level="small" status="warning">
            Copy this invite code now. You won't see it again.
          </Text.Text>
          <Code.Snippet label="Invite code" code={[[token]]} plain />
          {core != null &&
            (Core.isLoopback(core.host) ? (
              <Text.Text level="small" color={9}>
                This Core's address works only on this computer, so share the code.
              </Text.Text>
            ) : (
              <CopyLinks
                links={Core.createInviteLinks(core, token)}
                browserRedeems={!core.insecure || passwordAccepted}
              />
            ))}
        </Flex.Box>
      )}
    </Flex.Box>
  );
};
