// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { errors, type observe } from "@synnaxlabs/x";

import { calculation } from "@/calculation";
import { channel } from "@/channel";
import { InternalError } from "@/errors";
import type { query } from "@/query";
import { resource } from "@/resource";

export interface Result {
  readonly key: channel.Key;
  readonly variant: "used" | "hidden" | "unused" | "unavailable" | "unresolved";
  readonly rows: readonly {
    readonly resource: resource.Resource;
    readonly direction: channel.Direction;
  }[];
  readonly output?: channel.Key;
}

/** The use that a refresh looks for, by its record and its direction. */
export interface Target extends Pick<channel.Use, "id" | "direction"> {}

export interface Handle {
  readonly current: Result | Error | undefined;
  /** Check that the returned object is still current immediately before dispatch. */
  refresh: (target?: Target) => Promise<Result | undefined>;
  close: () => void;
}

export interface Tools {
  /** Reads fresh uses and names. Close the handle when the selection changes. */
  inspectChannel: (key: channel.Key, notify: () => void) => Handle;
}

export interface Config {
  cache: query.Cache;
  cacheEnabled: boolean;
  closing: AbortSignal;
  bind: (
    key: channel.Key,
    changed: () => void,
  ) => {
    read: (used: boolean) => Promise<Pick<channel.Payload, "key" | "uses"> | undefined>;
    close: () => void;
  };
  resources: {
    changes: observe.Observable<string[]>;
    read: (ids: resource.ID[]) => Promise<resource.Resource[]>;
  };
  calculation: (
    id: string,
  ) => Promise<{ key: string; output: channel.Key } | undefined>;
  output: (
    key: channel.Key,
  ) => Promise<Pick<channel.Payload, "key" | "calculation"> | undefined>;
}

const open = (
  { cache, cacheEnabled, closing, bind, resources, calculation, output }: Config,
  key: channel.Key,
  onChange: () => void,
): Handle => {
  const notify = () => {
    try {
      onChange();
    } catch (cause) {
      cache.onError(new InternalError("notify", { cause, records: "channel uses" }));
    }
  };
  let current: Handle["current"];
  let revision = 0;
  let closed = false;
  let starting = true;
  let opening = false;
  const selected = resource.idToString({ type: "channel", key: String(key) });
  const watched = new Set<string>();
  const revoke = () => {
    const next = ++revision;
    watched.clear();
    if (current != null) {
      current = undefined;
      notify();
    }
    return next;
  };
  const changed = () => {
    if (!starting) void refresh(undefined, true);
  };
  const source = bind(key, changed);
  const stop = [
    source.close,
    resources.changes.onChange((keys) => {
      if (keys.some((k) => selected === k || watched.has(k))) changed();
    }),
    cache.onMissed(changed),
    cache.onStreamDown(() => {
      opening = false;
      revoke();
    }),
    cache.onEpoch((epoch) => {
      if (epoch === 0) revoke();
      else if (!opening) changed();
    }),
  ];

  const read = async (
    valid: () => boolean,
    target?: Target,
  ): Promise<Result | undefined> => {
    const found = await source.read(true);
    if (!valid()) return;
    if (found == null) {
      const unused = await source.read(false);
      return { key, variant: unused?.key === key ? "unused" : "unavailable", rows: [] };
    }
    if (found.key !== key || found.uses == null)
      throw new Error("Missing channel uses");
    if (found.uses.length === 0) return { key, variant: "hidden", rows: [] };
    const ids = new Map(found.uses.map(({ id }) => [resource.idToString(id), id]));
    for (const id of ids.keys()) watched.add(id);
    const names = await resources.read([...ids.values()]);
    if (!valid()) return;
    const byID = new Map(names.map((item) => [item.key, item]));
    const rows = found.uses.flatMap(({ id, direction }) => {
      const item = byID.get(resource.idToString(id));
      return item == null ? [] : [{ resource: item, direction }];
    });
    const result: Result = {
      key,
      variant: rows.length > 0 ? "used" : "unresolved",
      rows,
    };
    if (
      target?.id.type !== "calculation" ||
      !rows.some(
        (row) =>
          row.direction === target.direction &&
          resource.idsEqual(row.resource.id, target.id),
      )
    )
      return result;
    const owner = await calculation(target.id.key);
    if (
      !valid() ||
      owner?.key !== target.id.key ||
      owner.output <= 0 ||
      (target.direction === "write" && owner.output !== key)
    )
      return result;
    watched.add(resource.idToString({ type: "channel", key: String(owner.output) }));
    const channel = await output(owner.output);
    if (channel?.key !== owner.output || channel.calculation !== owner.key)
      return result;
    return { ...result, output: owner.output };
  };

  const refresh = async (
    target?: Target,
    background = false,
  ): Promise<Result | undefined> => {
    if (closed) return;
    const ticket = revoke();
    const active = () => !closed && revision === ticket;
    const valid = () => active() && cache.live;
    try {
      // One frame can invalidate both the links and their names.
      if (background) await cache.applied();
      if (!active()) return;
      opening = cache.epoch === 0;
      await cache.ensureStreaming();
      if (active()) opening = false;
      if (!cacheEnabled)
        throw new Error("Enable the client cache to inspect channel uses.");
      if (!valid()) return;
      const result = await read(valid, target);
      if (!valid() || result == null) return;
      await cache.applied();
      if (!valid()) return;
      current = result;
    } catch (exc) {
      if (!active()) return;
      opening = false;
      current = errors.fromUnknown(exc);
    }
    notify();
    return valid() && !(current instanceof Error) ? current : undefined;
  };
  const close = () => {
    if (closed) return;
    closed = true;
    closing.removeEventListener("abort", close);
    stop.forEach((detach) => detach());
    revoke();
  };
  if (closing.aborted) close();
  else {
    closing.addEventListener("abort", close);
    starting = false;
    void refresh();
  }
  return {
    get current() {
      return current;
    },
    refresh,
    close,
  };
};

export const createTools = (config: Config): Tools => ({
  inspectChannel: (key, notify) => open(config, key, notify),
});

export const lookups = (
  unary: UnaryClient,
): Pick<Config, "calculation" | "output"> => ({
  calculation: async (key) => {
    const res = await unary.send(
      "/calculation/retrieve",
      { where: { key: { eq: key } } },
      calculation.retrieveRequestZ,
      calculation.retrieveResponseZ,
    );
    return res.calculations[0];
  },
  output: async (key) => {
    const res = await unary.send(
      "/channel/retrieve",
      { where: { key: { eq: key } } },
      channel.retrieveRequestZ,
      channel.retrieveResponseZ,
    );
    return res.channels[0];
  },
});
