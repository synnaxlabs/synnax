// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Synnax } from "@synnaxlabs/pluto";
import { url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Connection as PlatformConnection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Trust } from "@/platform/trust";
import { Session } from "@/session";

/* Rejected credentials, an unlicensed Core, and an incompatible Core mean the Core
   answered, so the island stays nominal and the surface behind it carries the error. */
const ANSWERED: connection.Reason[] = ["auth", "unlicensed", "incompatible"];

interface Summary {
  variant: connection.Status["variant"];
  label: string;
}

const summarize = (status?: connection.Status | null): Summary => {
  if (status == null)
    return { variant: "loading", label: PlatformConnection.VARIANT_LABELS.loading };
  if (status.variant === "error" && ANSWERED.includes(status.details.reason))
    return { variant: "success", label: PlatformConnection.VARIANT_LABELS.success };
  return { variant: status.variant, label: PlatformConnection.label(status) };
};

export interface ConnectionCore extends Session.Core.Trust {
  name: string;
  host: string;
  port: number | string;
  insecure?: boolean;
}

export interface ConnectionProps {
  /** Identity of the Core the surface works against; null hides it. */
  core?: ConnectionCore | null;
}

/**
 * The status of the target Core, as an icon with its name and address on hover. The
 * live client status is authoritative when the target is the active connection;
 * otherwise a one-shot check reports reachability.
 */
export const Connection = ({ core }: ConnectionProps): ReactElement | null => {
  const client = Synnax.use();
  const live = Synnax.useConnectionStatus();
  const isActive =
    client != null &&
    core != null &&
    client.params.host === core.host &&
    Number(client.params.port) === Number(core.port) &&
    (core.insecure ?? false) === client.params.insecure;
  const reach: Session.Core.Reach | undefined =
    core == null
      ? undefined
      : { ...core, port: Number(core.port), insecure: core.insecure ?? false };
  const stopped = Session.Core.useProxyStatus(reach);
  const checked = Synnax.useCheckConnection(
    isActive || reach == null || stopped != null
      ? null
      : Session.Core.reachParamsOf(reach),
  );
  const status = isActive ? live : checked;
  const untrusted = Trust.useStatus(reach, status);
  if (core == null) return null;
  const { variant, label } = summarize(stopped ?? untrusted ?? status);
  return (
    <Tooltip.Dialog location="bottom">
      <Flex.Box y gap="tiny">
        <Text.Text status={variant} weight={650}>
          {label}
        </Text.Text>
        <Text.Text color={9} weight={450}>
          {core.name}
        </Text.Text>
        <Text.Text level="small" color={9}>
          {url.formatAddress(core.host, Number(core.port))}
        </Text.Text>
      </Flex.Box>
      <Button.Button
        aria-label={label}
        variant="outlined"
        size="medium"
        rounded="small"
        preventClick
        className={CSS.BE("shell", "connection")}
      >
        <Status.Indicator variant={variant} />
      </Button.Button>
    </Tooltip.Dialog>
  );
};
