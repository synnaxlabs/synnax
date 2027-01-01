// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, Synnax as Client } from "@synnaxlabs/client";
import { link as update } from "@synnaxlabs/client/link/internal";
import { Link, Synnax } from "@synnaxlabs/pluto";
import { errors, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { type Problem, retrieveProblems } from "@/feature/core-link/problems";
import { Core } from "@/platform/core";

/** Each read asks once for each Driver, and the answer changes only with a release. */
const DRIVERS_INTERVAL = TimeSpan.seconds(30);

/** What the page knows of one Core now. */
export interface Reading {
  /** The client of the Core, once it is open. */
  client: Client | null;
  /** Null before the first answer, and while the Core does not answer. */
  problems: Problem[] | null;
  /** Why the Core does not answer. */
  error: Error | null;
  /** Whether a Driver of the Core can update to the release of the Core. */
  hasOldDrivers?: boolean;
  /** The status of the link. Absent for this Core. */
  status?: link.Status;
}

export interface ReaderProps {
  /** Called with each new reading, or with null when the page stops to read. */
  onChange: (reading: Reading | null) => void;
}

interface ProblemsReaderProps extends ReaderProps, Pick<Reading, "status"> {}

const ProblemsReader = ({ status, onChange }: ProblemsReaderProps): null => {
  const client = Synnax.use();
  const connected = Core.useConnected();
  const { data, error } = Core.usePoll(retrieveProblems);
  const hasOldDrivers =
    Core.usePoll(update.hasOldDrivers, DRIVERS_INTERVAL).data ?? false;
  // An old answer that still shows would look like good news.
  const problems = connected && error == null ? data : null;
  useEffect(() => {
    onChange({ client, problems, error, hasOldDrivers, status });
  }, [client, problems, error, hasOldDrivers, status]);
  return null;
};

/** Reads this Core for as long as it is mounted. */
export const HereReader = ({ onChange }: ReaderProps): ReactElement => {
  useEffect(() => () => onChange(null), []);
  return <ProblemsReader onChange={onChange} />;
};

interface Opened {
  client: Client | null;
  error: Error | null;
}

const CLOSED: Opened = { client: null, error: null };

/** Holds a client of the Core that a link leads to while enabled. */
const useLinkedClient = (key: link.Key, enabled: boolean): Opened => {
  const client = Synnax.use();
  const [opened, setOpened] = useState<Opened>(CLOSED);
  useEffect(() => {
    if (client == null || !enabled) return;
    let there: Client | null = null;
    let stopped = false;
    const close = (): void => {
      there?.close().catch((e: unknown) => console.error("failed to close client", e));
    };
    const open = async (): Promise<void> => {
      try {
        there = await client.links.open(key);
      } catch (e) {
        if (!stopped) setOpened({ client: null, error: errors.fromUnknown(e) });
        return;
      }
      if (stopped) close();
      else setOpened({ client: there, error: null });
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

export interface LinkReaderProps extends ReaderProps {
  linkKey: link.Key;
}

/**
 * Reads the Core that a link leads to for as long as it is mounted. It opens no client
 * while the link is down, so a Core that is away costs nothing.
 */
export const LinkReader = ({
  linkKey,
  onChange,
}: LinkReaderProps): ReactElement | null => {
  const { data } = Link.useResult({ key: linkKey, includeStatus: true });
  const status = data?.status;
  const { client, error } = useLinkedClient(
    linkKey,
    status?.details.state === "connected",
  );
  useEffect(() => {
    if (client == null) onChange({ client, problems: null, error, status });
  }, [client, error, status]);
  useEffect(() => () => onChange(null), []);
  if (client == null) return null;
  return (
    <Synnax.ClientProvider client={client}>
      <ProblemsReader status={status} onChange={onChange} />
    </Synnax.ClientProvider>
  );
};
