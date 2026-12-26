// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, resource, type Synnax as Client } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { useLayoutEffect, useState } from "react";

import { Synnax } from "@/synnax";

type Handle = ReturnType<Client["forPluto"]["inspectChannel"]>;

interface Visit {
  client: Client;
  key: channel.Key;
  handle: Handle;
  active: () => boolean;
}

interface Snapshot {
  visit: Visit;
  current: Handle["current"];
}

interface Inspector {
  current: Handle["current"];
  refresh: () => void;
  activate: (
    target: Pick<channel.Use, "id" | "direction">,
    dispatch: (record: resource.Resource, output?: channel.Key) => void,
    onSelect?: () => void,
  ) => Promise<void>;
}

/** Reads one visit to a selected channel and rechecks its uses before opening one. */
export const useInspector = (
  key: channel.Key,
  isSelected: () => boolean,
): Inspector => {
  const client = Synnax.useCurrent();
  const selected = useSyncedRef(isSelected);
  const [snapshot, setSnapshot] = useState<Snapshot>();
  useLayoutEffect(() => {
    if (client == null) return;
    let active = false;
    const publish = () => {
      if (active) setSnapshot({ visit, current: handle.current });
    };
    const handle = client.forPluto.inspectChannel(key, publish);
    const visit = { client, key, handle, active: () => active };
    active = true;
    publish();
    return () => {
      active = false;
      handle.close();
    };
  }, [client, key]);

  const shown =
    snapshot?.visit.client === client && snapshot.visit.key === key
      ? snapshot
      : undefined;
  const visit = shown?.visit;
  const current = shown?.current;
  const owns = (result: Handle["current"]) =>
    visit != null &&
    visit.active() &&
    selected.current() &&
    visit.handle.current === result;
  const refresh = () => {
    if (visit != null && owns(current)) void visit.handle.refresh();
  };
  const activate: Inspector["activate"] = async (target, dispatch, onSelect) => {
    const resolve = (result: Handle["current"]) => {
      if (
        result == null ||
        result instanceof Error ||
        result.key !== key ||
        result.variant !== "used" ||
        !owns(result)
      )
        return;
      const { direction, id } = target;
      return result.rows.find(
        ({ direction: d, resource: r }) =>
          d === direction && resource.idsEqual(r.id, id),
      );
    };
    if (visit == null || resolve(current) == null) return;
    const next = await visit.handle.refresh(target);
    if (next == null || resolve(next) == null) return;
    onSelect?.();
    const row = resolve(next);
    if (row != null) dispatch(row.resource, next.output);
  };
  return { current, refresh, activate };
};
