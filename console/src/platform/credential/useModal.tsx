// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/credential/useModal.css";

import type { resource } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Credential, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { Core } from "@/platform/core";
import { APIKey } from "@/platform/credential/apikey";
import { OIDC } from "@/platform/credential/oidc";
import { Password } from "@/platform/credential/password";
import { Reset } from "@/platform/credential/Reset";
import { Session } from "@/platform/credential/session";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface ModalParams {
  /** The user or rack whose credentials to manage. */
  subject: resource.ID;
  title?: string | string[];
}

interface PasswordInviteProps {
  subject: resource.ID;
  onMessage: (message: string | null) => void;
}

// Without a provider, only a user with no password yet can redeem an invite.
const PasswordInvite = ({
  subject,
  onMessage,
}: PasswordInviteProps): ReactElement | null => {
  const passwords = Credential.Password.useResult({ subject });
  if (passwords.data == null || passwords.data.length > 0) return null;
  return <OIDC.Invite subject={subject} onMessage={onMessage} />;
};

const Credentials = ({
  subject,
  title,
}: Modals.ContentProps<ModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const { password, oidc } = Core.useAcceptedMethods(client?.params);
  const [message, setMessage] = useState<string | null>(null);
  return (
    <Modal.Frame className={CSS.B("credential")}>
      <Modal.Header icon={<Icon.Lock />}>{title ?? "Sign-in"}</Modal.Header>
      <Modal.Body>
        <Flex.Box y gap="large">
          <Flex.Box y>
            <Text.Text level="h5">API keys</Text.Text>
            <APIKey.Table subject={subject} />
          </Flex.Box>
          {subject.type === "user" && password && (
            <Flex.Box y>
              <Text.Text level="h5">Password</Text.Text>
              <Password.Form subject={subject} onMessage={setMessage} />
            </Flex.Box>
          )}
          {subject.type === "user" && oidc && (
            <OIDC.Section subject={subject} onMessage={setMessage} />
          )}
          {subject.type === "user" && oidc && (
            <OIDC.Invite subject={subject} onMessage={setMessage} />
          )}
          {subject.type === "user" && password && !oidc && (
            <PasswordInvite subject={subject} onMessage={setMessage} />
          )}
          {subject.type === "user" && (
            <Session.Section subject={subject} onMessage={setMessage} />
          )}
          {subject.type === "user" && (
            <Reset subject={subject} onMessage={setMessage} />
          )}
        </Flex.Box>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.Start>
          {message != null && <Status.Summary variant="success" message={message} />}
        </Nav.Bar.Start>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useModal = Modals.create<ModalParams>(Credentials);
