// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Action } from "@reduxjs/toolkit";
import type { connection } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { destructor } from "@synnaxlabs/x";
import { useEffect, useState } from "react";
import { useStore } from "react-redux";

import type { Callbacks, Params, Synchronizers } from "@/session/synchronizer/create";

/**
 * Whether the client made first contact with the Core since its last cold reset: its
 * stream of changes went live, or the Core denied the stream. A denial starts no epoch.
 */
export const madeContact = ({
  epoch,
  streamDenied,
}: connection.StatusDetails): boolean => epoch >= 1 || streamDenied;

interface Mounted<S, A extends Action> extends Callbacks<S, A> {
  name: string;
}

/**
 * Mounts the given synchronizers in a single effect. Listeners mount before the first
 * reconcile; reconciles run sequentially in array order at first contact, when the
 * client learns the cluster key after that contact, on every epoch bump, and when the
 * Core denies the stream of changes. Remounts only on client change.
 * @returns whether a full reconcile pass has completed since the last return-to-cold:
 * false until the first pass finishes, reset on client change, when the client learns
 * the cluster key after first contact, and when another Core replaces the one at the
 * address.
 */
export const use = <S, A extends Action>(
  synchronizers: Synchronizers<S, A>,
): boolean => {
  "use no memo"; // Calls a hook per synchronizer; each window passes one fixed list.
  const store = useStore<S, A>();
  const client = Synnax.use();
  const [verified, setVerified] = useState(false);
  const entries: Mounted<S, A>[] = synchronizers.map(({ name, use }) => ({
    name,
    // eslint-disable-next-line synnax/react-compiler
    ...use(),
  }));
  // Epoch-triggered reconciles read the ref so they always see the latest
  // hook closures.
  const entriesRef = useSyncedRef(entries);
  useEffect(() => {
    if (client == null) return;
    setVerified(false);
    // The provider closes a replaced client before this effect tears down, so work it
    // started can settle after the close. Its results, failures included, no longer
    // describe the Core.
    let released = false;
    const closed = (): boolean =>
      released || client.connection.status.variant === "disabled";
    const params: Params<S, A> = { client, store, ended: closed };
    // A pass finishing after its cold reset must not count: it verified against a Core
    // the client no longer mirrors.
    let generation = 0;
    const destructors = entriesRef.current.flatMap(
      ({ listen }) => listen?.(params) ?? [],
    );
    const reconcile = async (): Promise<void> => {
      const gen = generation;
      const ended = (): boolean => gen !== generation || closed();
      for (const synchronizer of entriesRef.current) {
        if (synchronizer.reconcile == null) continue;
        if (ended()) return;
        try {
          await synchronizer.reconcile({ ...params, ended });
        } catch (err) {
          if (ended()) return;
          console.error(`${synchronizer.name} reconcile failed`, err);
        }
      }
      if (gen === generation) setVerified(true);
    };
    // The connection machine demands the change stream itself; the host only reacts to
    // the facts it publishes. A new epoch, a denial, or a cluster key first learned
    // after contact starts a pass. A new cluster key means another Core, so nothing
    // verified still holds; a denied stream keeps the epoch at 0, so only the key shows
    // the replacement.
    const { connection } = client;
    let { epoch, streamDenied, clusterKey } = connection.status.details;
    if (madeContact(connection.status.details)) void reconcile();
    destructors.push(
      connection.onChange(({ details }) => {
        const replaced = clusterKey !== "" && details.clusterKey !== clusterKey;
        // The stream can go live before the first check names the cluster. The pass at
        // that contact ran without the key, so it verified nothing about the partition.
        const named =
          clusterKey === "" && details.clusterKey !== "" && madeContact(details);
        const advanced = details.epoch > 0 && details.epoch !== epoch;
        const denied = details.streamDenied && !streamDenied;
        ({ epoch, streamDenied, clusterKey } = details);
        if (replaced || named) {
          generation += 1;
          setVerified(false);
        }
        if (advanced || denied || named) void reconcile();
      }),
    );
    return () => {
      released = true;
      generation += 1;
      destructor.unwind(...destructors);
    };
  }, [client, store]);
  return verified;
};
