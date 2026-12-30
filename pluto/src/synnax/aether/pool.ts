// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, Synnax } from "@synnaxlabs/client";
import { TimeSpan } from "@synnaxlabs/x";

// A tab that moves, or the next tab of the same Core, takes the client again.
const LINGER = TimeSpan.seconds(30);

interface Entry {
  client: Synnax;
  holders: number;
  timer?: ReturnType<typeof setTimeout>;
}

/**
 * Pool holds one client for each linked Core, however many readers it has. A client
 * uses the login of the parent, so close the pool before the parent.
 */
export class Pool {
  private readonly entries = new Map<link.Key, Entry>();

  constructor(private readonly parent: Synnax) {}

  /** Returns the client of the Core of a link, and holds it until the release. */
  acquire(key: link.Key): Synnax {
    let entry = this.entries.get(key);
    if (entry == null) {
      // links.open is async only because it checks that the link exists. The worker
      // takes its client in a synchronous update, so the prototype skips that check.
      entry = { client: this.parent.links["connect"](key), holders: 0 };
      this.entries.set(key, entry);
    }
    clearTimeout(entry.timer);
    entry.holders++;
    return entry.client;
  }

  /** Gives up one hold. A client that nothing holds closes after a while. */
  release(key: link.Key): void {
    const entry = this.entries.get(key);
    if (entry == null) return;
    entry.holders--;
    if (entry.holders > 0) return;
    entry.timer = setTimeout(() => {
      this.entries.delete(key);
      closeClient(entry.client);
    }, LINGER.milliseconds);
  }

  /** Closes each client. A later release does nothing. */
  close(): void {
    this.entries.forEach(({ client, timer }) => {
      clearTimeout(timer);
      closeClient(client);
    });
    this.entries.clear();
  }
}

const closeClient = (client: Synnax): void => {
  client
    .close()
    .catch((e: unknown) => console.error("failed to close linked client", e));
};
