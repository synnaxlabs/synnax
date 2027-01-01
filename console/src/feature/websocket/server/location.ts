// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { tls, websocket } from "@synnaxlabs/client";

import { Device } from "@/platform/device";

/** The scheme of the URL of each transport. */
export const SCHEMES: Record<tls.TransportType, string> = {
  tls: "wss",
  plaintext: "ws",
};

/**
 * @returns the URL that the Driver connects to, without its query parameters. The
 * location of the server hides its scheme.
 */
export const formatLocation = ({
  transport,
  address,
  path,
}: Pick<websocket.server.Server, "transport" | "address" | "path">): string => {
  const shownPath = path === "" || path.startsWith("/") ? path : `/${path}`;
  return `${SCHEMES[transport.type]}://${Device.formatAddress(address.host, address.port)}${shownPath}`;
};
