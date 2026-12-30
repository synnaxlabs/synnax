// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, resource } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Credential, Synnax } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";
import { type ReactElement, useEffect } from "react";

import { Modals } from "@/platform/modals";

const nameOf = ({ origin }: auth.Session): string =>
  origin == null || origin.client === "" ? "Unknown client" : origin.client;

// A session with no origin is from an earlier release, so it is older than the others.
const createdOf = ({ origin }: auth.Session): bigint => origin?.created.valueOf() ?? 0n;

const describe = ({ origin, lastActive }: auth.Session, current: boolean): string => {
  const times: string[] = [];
  if (origin != null)
    times.push(`opened ${origin.created.toString("dateTime", "local")}`);
  // The Core stores a use only about once per quarter of the idle timeout, so the session
  // was in use at this time and maybe after it. A new session holds its opening time.
  if (!current && (origin == null || lastActive.after(origin.created)))
    times.push(`last used ${lastActive.toString("dateTime", "local")} or later`);
  const text = times.join(", ");
  if (origin == null || origin.address === "") return strings.capitalize(text);
  return `${origin.address}, ${text}`;
};

interface RowProps {
  session: auth.Session;
  current: boolean;
  onLogOut?: () => void;
}

const Row = ({ session, current, onLogOut }: RowProps): ReactElement => {
  const description = describe(session, current);
  return (
    <Flex.Box x align="center" justify="between" gap="medium">
      <Flex.Box y gap="tiny" grow>
        <Flex.Box x align="center" gap="small">
          <Text.Text weight={500} overflow="fade" title={nameOf(session)}>
            {nameOf(session)}
          </Text.Text>
          {current && <Badge.Badge>This session</Badge.Badge>}
        </Flex.Box>
        {description !== "" && (
          <Text.Text level="small" color={9}>
            {description}
          </Text.Text>
        )}
      </Flex.Box>
      {onLogOut != null && (
        <Button.Button variant="text" tooltip="Log out session" onClick={onLogOut}>
          <Icon.Logout />
        </Button.Button>
      )}
    </Flex.Box>
  );
};

const API_KEY_NOTE =
  "A client that uses an API key logs in again by itself. To stop it, delete its key.";

export interface SectionProps {
  /** The user whose sessions to list. */
  subject: resource.ID;
  /** Receives the result of a change, or null when a new one starts. */
  onMessage: (message: string | null) => void;
}

/**
 * Lists a user's sessions, newest first. The caller can log them out when it is that
 * user or may delete that user, except for its own session.
 */
export const Section = ({ subject, onMessage }: SectionProps): ReactElement => {
  const client = Synnax.use();
  const own = client?.auth.subject?.key === subject.key;
  const canLogOut = Access.useDeleteGranted(subject) || own;
  const query = { subject };
  const sessions = Credential.Session.useResult(query);
  const refresh = Credential.Session.useRefresh();
  const invalidate = Credential.Session.useInvalidate();
  // This read has no live updates, so a change made here fetches it again.
  const { update: logOut } = Credential.Session.useDelete({
    afterSuccess: ({ data }) => {
      refresh(query);
      onMessage(
        data.length === 1 ? "Logged out session" : `Logged out ${data.length} sessions`,
      );
    },
  });
  // Drop the answer on unmount so the next mount shows sessions opened or ended since.
  useEffect(() => () => invalidate(query), []);
  const currentKey = client?.auth.session?.key;
  const sorted = [...(sessions.data ?? [])].sort((a, b) =>
    Number(createdOf(b) - createdOf(a)),
  );
  const others = sorted.filter((s) => s.key !== currentKey).map((s) => s.key);
  const confirm = Modals.useConfirm();
  const handleLogOut = (keys: auth.SessionKey[], message: string): void => {
    onMessage(null);
    void confirm({
      message,
      description: API_KEY_NOTE,
      confirm: { label: "Log out" },
      title: "Log out sessions",
      icon: <Icon.Logout />,
    }).then((confirmed) => {
      if (confirmed === true) logOut(keys);
    });
  };
  const allLabel = own ? "Log out other sessions" : "Log out all sessions";
  return (
    <Flex.Box y>
      <Text.Text level="h5">Sessions</Text.Text>
      {sessions.variant === "error" && (
        <Text.Text status="error">{sessions.status.message}</Text.Text>
      )}
      {sorted.map((s) => (
        <Row
          key={s.key}
          session={s}
          current={s.key === currentKey}
          onLogOut={
            canLogOut && s.key !== currentKey
              ? () => handleLogOut([s.key], `Log out ${nameOf(s)}?`)
              : undefined
          }
        />
      ))}
      {sessions.data?.length === 0 && (
        <Text.Text level="small" color={9}>
          No open sessions
        </Text.Text>
      )}
      {canLogOut && others.length > 0 && (
        <Button.Button
          variant="outlined"
          status="error"
          onClick={() => handleLogOut(others, `${allLabel}?`)}
        >
          <Icon.Logout />
          {allLabel}
        </Button.Button>
      )}
    </Flex.Box>
  );
};
