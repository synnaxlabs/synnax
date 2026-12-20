// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { url } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Connection as PlatformConnection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Island } from "@/platform/shell/Island";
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

export interface ConnectionCore {
  name: string;
  host: string;
  port: number | string;
  insecure?: boolean;
  cnsa2?: boolean;
}

export interface ConnectionProps {
  /** Identity of the Core the surface works against; null hides the island. */
  core?: ConnectionCore | null;
  /** A dialog the island opens on click. Omit it for an island that only reports. */
  menu?: ReactNode;
}

/**
 * Connection island: the target Core's identity and reachability. The live
 * client status is authoritative when the target is the active connection;
 * otherwise a one-shot check reports reachability.
 */
export const Connection = ({ core, menu }: ConnectionProps): ReactElement | null => {
  const client = Synnax.use();
  const live = Synnax.useConnectionStatus();
  const isActive =
    client != null &&
    core != null &&
    client.params.host === core.host &&
    Number(client.params.port) === Number(core.port) &&
    (core.insecure ?? false) === client.params.insecure;
  const stopped = Session.Core.proxyStatusOf(core?.cnsa2);
  const checked = Synnax.useCheckConnection(
    isActive || core == null || stopped != null
      ? null
      : Session.Core.reachParamsOf({
          host: core.host,
          port: Number(core.port),
          insecure: core.insecure ?? false,
          cnsa2: core.cnsa2,
        }),
  );
  if (core == null) return null;
  const { variant, label } = summarize(stopped ?? (isActive ? live : checked));
  const content = (
    <>
      <Status.Indicator
        variant={variant}
        className={CSS.BE("shell", "connection-dot")}
      />
      <Text.Text
        color={10}
        weight={500}
        overflow="fade"
        className={CSS.BE("shell", "connection-name")}
      >
        {core.name}
      </Text.Text>
      <Text.Text
        color={9}
        overflow="fade"
        className={CSS.BE("shell", "connection-address")}
      >
        {url.formatAddress(core.host, Number(core.port))}
      </Text.Text>
      <Text.Text status={variant} className={CSS.BE("shell", "connection-status")}>
        {label}
      </Text.Text>
    </>
  );
  if (menu == null)
    return (
      <Island
        gap="medium"
        className={CSS.BE("shell", "connection")}
        data-tauri-drag-region
      >
        {content}
      </Island>
    );
  return (
    <Dialog.Frame>
      <Island className={CSS.BE("shell", "connection")}>
        <Dialog.Trigger
          aria-label="Core menu"
          hideCaret
          variant="text"
          size="medium"
          gap="medium"
          className={CSS.BE("shell", "connection-trigger")}
        >
          {content}
        </Dialog.Trigger>
      </Island>
      {menu}
    </Dialog.Frame>
  );
};
