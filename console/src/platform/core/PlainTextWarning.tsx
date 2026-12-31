// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Address } from "@/platform/address";
import type { Session } from "@/session";

export interface PlainTextWarningProps extends Pick<
  Session.Core.Core,
  "host" | "insecure"
> {}

/**
 * Warns that a password goes to the Core in plain text. Renders nothing for a
 * connection with TLS, or for one that stays on this computer.
 */
export const PlainTextWarning = ({
  host,
  insecure,
}: PlainTextWarningProps): ReactElement | null => {
  if (!insecure || host.trim() === "" || Address.isLoopback(host)) return null;
  return (
    <Text.Text level="small" status="warning" flow>
      This connection has no TLS, so others on the network can read your password. Use
      TLS if the Core supports it.
    </Text.Text>
  );
};
