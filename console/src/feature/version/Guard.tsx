// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/version/Guard.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { url } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useEffect,
} from "react";

import { Shell } from "@/feature/shell";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Shell as PlatformShell } from "@/platform/shell";
import { Version } from "@/platform/version";
import { Session } from "@/session";

const UPDATE_DOCS_URL =
  "https://docs.synnaxlabs.com/reference/enterprise/upgrade#update-the-console-and-drivers";

interface MismatchProps {
  clientVersion: string;
  nodeVersion: string;
}

const Mismatch = ({ clientVersion, nodeVersion }: MismatchProps): ReactElement => {
  const target = Session.Core.useSelectSelected();
  const logOut = Core.useLogOut();
  const check = Version.useCheck();
  // A breaking update moves the Console past the Core, so it cannot fix the mismatch.
  const updatable =
    check.variant === "success" &&
    check.available != null &&
    check.available.variant !== "breaking";
  const openInfo = Version.useInfoModal();
  const href =
    target == null
      ? undefined
      : `${target.insecure ? "http" : "https"}://${url.formatAddress(target.host, target.port)}`;
  return (
    <Shell.Frame className={CSS.B("version-mismatch")} connection={target}>
      <Flex.Box
        y
        align="center"
        justify="center"
        gap="huge"
        className={CSS.BE("version-mismatch", "body")}
      >
        <PlatformShell.Mark />
        <Flex.Box y align="center" gap="small" full="x">
          <Text.Text
            level="h4"
            weight={500}
            color={11}
            className={CSS.BE("version-mismatch", "text")}
          >
            {`Console ${Version.format(clientVersion)} cannot work with Core ${Version.format(nodeVersion)}`}
          </Text.Text>
          <Text.Text level="p" color={9} className={CSS.BE("version-mismatch", "text")}>
            The Console and the Core must have the same minor version.
          </Text.Text>
          {check.variant === "blocked" && (
            <Status.Summary
              className={CSS.BE("version-mismatch", "text")}
              status={check.status}
            />
          )}
          <Button.Button
            variant="text"
            size="small"
            href={UPDATE_DOCS_URL}
            target="_blank"
          >
            Learn how to update
            <Icon.OpenExternal />
          </Button.Button>
        </Flex.Box>
        <Flex.Box y gap="small" full="x">
          {updatable && (
            <Button.Button
              variant="filled"
              size="large"
              full="x"
              justify="center"
              onClick={() => openInfo()}
            >
              Update Console
            </Button.Button>
          )}
          <Button.Button
            variant={updatable ? "outlined" : "filled"}
            size="large"
            full="x"
            justify="center"
            href={href}
            target="_blank"
          >
            Open in browser
            <Icon.OpenExternal />
          </Button.Button>
          <Button.Button
            variant="outlined"
            size="large"
            full="x"
            justify="center"
            onClick={logOut}
          >
            Choose another Core
          </Button.Button>
        </Flex.Box>
      </Flex.Box>
    </Shell.Frame>
  );
};

export interface GuardProps extends PropsWithChildren {
  /** The location of the page, which the guard reloads. */
  location: Pick<Location, "origin" | "reload">;
}

/**
 * Renders the mismatch screen instead of its children while the last check of the Core
 * reports a different minor version than the Console. The screen lifts once a check
 * reports a matching version. A page that the selected Core served reloads instead,
 * because the Core serves the Console that matches it.
 */
export const Guard = ({ children, location }: GuardProps): ReactNode => {
  const { clientVersion, nodeVersion, clientServerCompatible } =
    Synnax.useConnectionStatus().details;
  const selected = Session.Core.useSelectSelected();
  const mismatched = nodeVersion != null && !clientServerCompatible;
  const reloads = selected != null && Core.servesPage(selected, location.origin);
  useEffect(() => {
    if (mismatched && reloads) location.reload();
  }, [mismatched, reloads, location]);
  if (!mismatched) return children;
  if (reloads) return null;
  return <Mismatch clientVersion={clientVersion} nodeVersion={nodeVersion} />;
};
