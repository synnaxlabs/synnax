// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation, Synnax as Client } from "@synnaxlabs/client";
import { Panel, Synnax } from "@synnaxlabs/pluto";
import { errors, TimeSpan } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import { Session } from "@/session";

const INTERVAL = TimeSpan.seconds(5);

/** @returns whether the Core answers the requests of the Console. */
export const useConnected = (): boolean => {
  const { variant } = Synnax.useConnectionStatus();
  return variant === "success" || variant === "warning";
};

/** @returns whether the surface shows. One outside every tab, such as a confirm, does. */
const useShows = (): boolean => {
  const inTab = Panel.useOptionalTabKey() != null;
  const visible = Session.Panel.useSelectIsTabVisible();
  return visible || !inTab;
};

interface Poll<Data> {
  /** The last answer, or null before the first one. */
  data: Data | null;
  /** Why the last read failed, or null when it did not. */
  error: Error | null;
}

const EMPTY: Poll<never> = { data: null, error: null };

interface ClientPoll<Data> extends Poll<Data> {
  client: Client | null;
}

interface UsePollReturn<Data> extends Poll<Data> {
  /** Reads again now. */
  refresh: () => void;
}

/**
 * Reads from the Core again and again while the Console is connected and the tab, if
 * any, shows. A Flux query loses its answer when a read fails. This keeps the last one,
 * so that the page stays, until the Console connects to another Core.
 * @param read - Reads the answer. It must be the same function in each render.
 */
export const usePoll = <Data>(
  read: (client: Client) => Promise<Data>,
): UsePollReturn<Data> => {
  const client = Synnax.use();
  const connected = useConnected();
  const shows = useShows();
  const [poll, setPoll] = useState<ClientPoll<Data>>({ ...EMPTY, client });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (client == null || !connected || !shows) return;
    let stopped = false;
    let next: ReturnType<typeof setTimeout> | undefined;
    // The next read waits for the answer to this one, so no old answer comes last.
    const refresh = async (): Promise<void> => {
      try {
        const data = await read(client);
        if (stopped) return;
        setPoll({ client, data, error: null });
      } catch (e) {
        if (stopped) return;
        const error = errors.fromUnknown(e);
        setPoll((prev) => ({
          ...(prev.client === client ? prev : EMPTY),
          client,
          error,
        }));
      }
      next = setTimeout(() => void refresh(), INTERVAL.milliseconds);
    };
    void refresh();
    return () => {
      stopped = true;
      clearTimeout(next);
    };
  }, [client, connected, shows, read, attempt]);
  const { data, error } = poll.client === client ? poll : EMPTY;
  return { data, error, refresh: () => setAttempt((prev) => prev + 1) };
};

/** Reads the state of the service of the Core. */
export const retrieveInfo = async (client: Client): Promise<installation.Info | null> =>
  await client.installation.retrieve();

/** @returns the state of the service of the Core, or null when there is none yet. */
export const useInfo = (): installation.Info | null => usePoll(retrieveInfo).data;
