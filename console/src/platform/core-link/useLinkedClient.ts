// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, Synnax as Client } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

export interface UseLinkedClientReturn {
  /** The client, or null until it is open. */
  client: Client | null;
  /** Why the other Core did not open a client. */
  error: Error | null;
}

const CLOSED: UseLinkedClientReturn = { client: null, error: null };

/**
 * Holds a client of the Core that a link leads to while enabled, and closes it after.
 * Enable it only while the link is connected: it does not try again on its own.
 */
export const useLinkedClient = (
  key: link.Key,
  enabled: boolean,
): UseLinkedClientReturn => {
  const client = Synnax.use();
  const [opened, setOpened] = useState<UseLinkedClientReturn>(CLOSED);
  useEffect(() => {
    if (client == null || !enabled) return;
    let linked: Client | null = null;
    let stopped = false;
    const close = (): void => {
      linked?.close().catch((e: unknown) => console.error("failed to close client", e));
    };
    const open = async (): Promise<void> => {
      try {
        linked = await client.links.open(key);
      } catch (e) {
        if (!stopped) setOpened({ client: null, error: errors.fromUnknown(e) });
        return;
      }
      if (stopped) close();
      else setOpened({ client: linked, error: null });
    };
    void open();
    return () => {
      stopped = true;
      setOpened(CLOSED);
      close();
    };
  }, [client, key, enabled]);
  return opened;
};
