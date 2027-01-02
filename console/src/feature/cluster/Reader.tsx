// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";

import { CoreLink } from "@/platform/core-link";

export interface ReaderProps extends PropsWithChildren {
  linkKey: link.Key;
  isConnected: boolean;
  /**
   * Called while there is no client, with why the other Core did not open one, or with
   * null when nothing is wrong.
   */
  onClosed: (key: link.Key, error: Error | null) => void;
}

/**
 * Gives its children the client of the Core that a link leads to. It opens none, and
 * renders nothing, while the link is down, so a Core that is away costs nothing.
 */
export const Reader = ({
  linkKey,
  isConnected,
  onClosed,
  children,
}: ReaderProps): ReactElement | null => {
  const { client, error } = CoreLink.useLinkedClient(linkKey, isConnected);
  useEffect(() => {
    if (client == null) onClosed(linkKey, error);
  }, [client, error]);
  if (client == null) return null;
  return <Synnax.ClientProvider client={client}>{children}</Synnax.ClientProvider>;
};
