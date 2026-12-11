// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax as Client } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { breaker, TimeSpan } from "@synnaxlabs/x";

import type { Link } from "@/platform/link";
import { Session } from "@/session";

const CONNECT_TIMEOUT = TimeSpan.seconds(10);
const SWAP_POLL_INTERVAL = TimeSpan.milliseconds(50);
const SWAP_POLL_BREAKER_CONFIG: breaker.Config = {
  baseInterval: SWAP_POLL_INTERVAL,
  scale: 1,
  maxRetries: Math.ceil(CONNECT_TIMEOUT.milliseconds / SWAP_POLL_INTERVAL.milliseconds),
};

// ConnectContext supplies connect with everything it needs to observe and mutate
// connection state without binding to React.
interface ConnectContext {
  getState: () => Session.State;
  getClient: () => Client | null;
  setActive: (key: string) => void;
  poll: breaker.Breaker;
}

// A Core's cached cluster is whichever one its address reached last, so the record a
// link resolves through can point somewhere else by now. Only the live connection
// answers for the address as it stands.
const verifyReached = (client: Client, clusterKey: string): Client => {
  const reached = client.connection.status.details.clusterKey;
  if (reached !== "" && reached !== clusterKey)
    throw new Error(`Connected to cluster ${reached}, not ${clusterKey}`);
  return client;
};

// connect returns a connected client for the cluster that a link names. When the Core
// that reaches the cluster is not active, connect makes it active and waits for the
// provider to replace the client. It builds no client, so it has nothing to close.
//
// It throws when no Core names the cluster, when the Core reaches a different cluster,
// when the poll stops before the client changes, or with the typed rejection of the
// client when the connection fails.
const connect = async (
  clusterKey: string,
  { getState, getClient, setActive, poll }: ConnectContext,
): Promise<Client> => {
  const state = getState();
  const core = Session.Core.selectByClusterKey(state, clusterKey);
  if (core == null) throw new Error(`No Core connects to cluster ${clusterKey}`);
  const prior = getClient();
  if (Session.Core.selectSelectedKey(state) === core.key && prior != null) {
    await prior.connect({ timeout: CONNECT_TIMEOUT });
    return verifyReached(prior, clusterKey);
  }
  setActive(core.key);
  while (true) {
    const client = getClient();
    if (client != null && client !== prior) {
      await client.connect({ timeout: CONNECT_TIMEOUT });
      return verifyReached(client, clusterKey);
    }
    if (!(await poll.wait()))
      throw new Error(`Timed out connecting to cluster ${clusterKey}`);
  }
};

// useLink returns a connect function that resolves a cluster key to a connected client.
// See connect for the resolution semantics.
export const useLink = (): Link.Connect => {
  const client = Synnax.use();
  const clientRef = useSyncedRef(client);
  const dispatch = Session.useDispatch();
  const store = Session.useStore();
  return (clusterKey) =>
    connect(clusterKey, {
      getState: () => store.getState(),
      getClient: () => clientRef.current,
      setActive: (key) => dispatch(Session.Core.select(key)),
      poll: new breaker.Breaker(SWAP_POLL_BREAKER_CONFIG),
    });
};
