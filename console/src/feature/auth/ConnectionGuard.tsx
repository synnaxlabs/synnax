// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/auth/ConnectionGuard.css";

import type { connection } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Errors, Synnax } from "@synnaxlabs/pluto";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useEffect,
  useState,
} from "react";

import { Question } from "@/feature/auth/Certificate";
import { Login } from "@/feature/auth/Login";
import { Shell } from "@/feature/shell";
import { Access } from "@/platform/access";
import { Connection } from "@/platform/connection";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Trust } from "@/platform/trust";
import { Session } from "@/session";

/**
 * Renders a splash instead of the workspace until the session settles and the
 * subject's permissions are cached. Rejected credentials return to the login
 * surface; a degraded live connection does not.
 */
export const ConnectionGuard = ({ children }: PropsWithChildren): ReactNode => {
  const client = Synnax.use();
  const status = Synnax.useConnectionStatus();
  const settled = Session.useSettled();
  if (client == null) return children;
  if (status.variant === "error" && status.details.reason === "auth") return <Login />;
  if (!settled) return <Splash status={status} />;
  return (
    <Access.PermissionsBoundary
      loading={<Splash status={status} />}
      FallbackComponent={PermissionsFallback}
    >
      {children}
    </Access.PermissionsBoundary>
  );
};

const PermissionsFallback = ({
  retry,
  ...props
}: Access.PermissionsFallbackProps): ReactElement => {
  const logOut = Core.useLogOut();
  return (
    <Errors.Fallback {...props}>
      <Button.Button variant="outlined" onClick={logOut}>
        <Icon.Logout />
        Log out
      </Button.Button>
      <Button.Button variant="filled" onClick={retry}>
        <Icon.Refresh />
        Retry
      </Button.Button>
    </Errors.Fallback>
  );
};

interface CountdownCoreProps {
  retry: NonNullable<connection.StatusDetails["retry"]>;
  checking: boolean;
}

const CountdownCore = ({ retry, checking }: CountdownCoreProps): ReactElement => {
  const remaining = Connection.useCountdown(retry.nextAt);
  return (
    <>
      <Text.Text level="h3" color={11} className={CSS.BE("connection", "countdown")}>
        {checking ? <Icon.Loading /> : `${remaining}s`}
      </Text.Text>
      <Text.Text level="small" color={9}>
        <Icon.Sync />
        {retry.attempt}
      </Text.Text>
    </>
  );
};

interface SplashProps {
  status: connection.Status;
}

const Splash = ({ status }: SplashProps): ReactElement => {
  const { variant, details } = status;
  const target = Session.Core.useSelectSelected();
  const connecting = !Session.Synchronizer.madeContact(details);
  const troubled =
    connecting &&
    (variant === "error" || details.error != null || details.retry != null);
  // Fast connections settle before this fires, so the card never flashes a spinner.
  const [revealed, setRevealed] = useState(false);
  useEffect(() => {
    const timeout = setTimeout(() => setRevealed(true), 300);
    return () => clearTimeout(timeout);
  }, []);
  const checking = Connection.useHeldChecking(details.checking);
  const core =
    troubled && details.retry != null ? (
      <CountdownCore retry={details.retry} checking={checking} />
    ) : undefined;
  return (
    // Trouble puts the connection detail in the card, so the island would repeat it.
    <Shell.Frame className={CSS.B("connection")} connection={troubled ? null : target}>
      <Flex.Box
        y
        align="center"
        justify="center"
        gap={8}
        className={CSS.cls(CSS.BE("connection", "body"), revealed && CSS.M("revealed"))}
      >
        <Status.Orbital core={<Logo.Mark>{core}</Logo.Mark>} />
        {troubled ? (
          <Trouble />
        ) : (
          <Status.Summary
            variant="loading"
            message={connecting ? status.message : "Preparing your workspace..."}
          />
        )}
      </Flex.Box>
    </Shell.Frame>
  );
};

const Trouble = (): ReactElement => {
  const activeKey = Session.Core.useSelectSelectedKey();
  const target = Session.Core.useSelectSelected();
  const reason = Session.Core.useProxyReason(target);
  // a page that a Core serves reaches it through the browser
  const { certificate } = Trust.use(target);
  const untrusted = Trust.statusOf(target, certificate);
  const logOut = Core.useLogOut();
  const openConnect = Core.useConnectModal();
  // a pinned dev Console logs in to its pinned Core, which would undo an edit
  const editable =
    activeKey != null &&
    Session.Runtime.CORE_SELECTABLE &&
    Core.detectConnection() == null;
  return (
    <Flex.Box y gap="large" full="x">
      <Connection.Target />
      {reason != null && (
        <Flex.Box y align="center" gap="small">
          <Status.Summary
            variant="error"
            message={Session.Core.proxyMessageOf(target)}
          />
          <Text.Text
            level="small"
            color={9}
            flow
            className={CSS.BE("connection", "proxy-reason")}
          >
            <Core.ProxyReason parts={reason} />
          </Text.Text>
        </Flex.Box>
      )}
      {target != null && certificate?.state === "unknown" && (
        <Flex.Box y align="center" gap="large">
          <Question core={target} ca={certificate.ca} />
        </Flex.Box>
      )}
      {reason == null && untrusted != null && certificate?.state !== "unknown" && (
        <Flex.Box y align="center" gap="small">
          <Status.Summary variant="error" message={untrusted.message} />
          <Text.Text
            level="small"
            color={9}
            flow
            className={CSS.BE("connection", "proxy-reason")}
          >
            {untrusted.description}
          </Text.Text>
        </Flex.Box>
      )}
      <Flex.Box y gap="small" full="x">
        <Connection.Retry variant="filled" size="large" full="x" justify="center" />
        <Flex.Box x gap="small" full="x" className={CSS.BE("connection", "actions")}>
          {editable && (
            <Button.Button
              variant="outlined"
              grow
              justify="center"
              onClick={() => openConnect({ coreKey: activeKey })}
            >
              <Icon.Edit />
              Edit connection
            </Button.Button>
          )}
          <Button.Button variant="outlined" grow justify="center" onClick={logOut}>
            <Icon.Logout />
            Log out
          </Button.Button>
        </Flex.Box>
      </Flex.Box>
    </Flex.Box>
  );
};
