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

import { Link } from "@/platform/link";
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

// connect resolves the cluster a link names to a connected client through
// whichever Core reaches it. If that Core is already active, its managed client's
// connect() is awaited and the client returned. Otherwise the active Core is switched,
// the provider-constructed replacement client is awaited (client identity changes only
// on a param change), and its connect() drives the outcome. No client is constructed
// here, so there is nothing to close.
//
// It throws if no Core names the cluster, if the Core reaches a different one, if the
// provider never swaps clients before the poll exhausts its retries, or with the
// client's typed rejection when the connection fails.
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

/**
 * useServedLink returns a connect function for a page that a Core serves. The page
 * talks to that Core alone, so connect waits until the person logs in, then checks that
 * the Core reaches the cluster the link names.
 */
export const useServedLink = (): Link.Connect => {
  const client = Synnax.use();
  const clientRef = useSyncedRef(client);
  const awaitClient = Link.useWaitFor(client != null);
  return async (clusterKey) => {
    await awaitClient();
    const active = clientRef.current;
    if (active == null) throw new Error("Lost the connection to the Core");
    await active.connect({ timeout: CONNECT_TIMEOUT });
    return verifyReached(active, clusterKey);
  };
};
