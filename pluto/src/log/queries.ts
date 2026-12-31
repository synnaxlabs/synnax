// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, log, project } from "@synnaxlabs/client";
import { array, verbs } from "@synnaxlabs/x";

import { Flux } from "@/flux";
import { Scope } from "@/log/scope";

const RESOURCE_NAME = "log";
const PLURAL_RESOURCE_NAME = "logs";

export type UseDeleteParams = log.Key | log.Key[];

export type RetrieveQuery = log.RetrieveSingleParams;

export const { use, useEnsure, useTombstone, createSelector } = Flux.createRetrieve<
  RetrieveQuery,
  log.Log
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.logs.retrieve(query.key),
  onChange: ({ client, query }, handler) =>
    client.logs.watch(query.key).onChange(handler),
  getCached: ({ client, query }) => client.logs.watch(query.key).getCached(),
  awaitCreation: true,
});

export type RetrieveMultipleQuery = {
  keys: log.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  log.Log[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => await client.logs.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.logs.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.logs.watch(keys).getCached(),
});

export interface KeyParams {
  key: log.Key;
}

export const useName = Scope.bindHook(createSelector(({ name }) => name));

export const useProject = Scope.bindHook(createSelector(({ project }) => project));

export const useTextStyle = Scope.bindHook(
  createSelector(({ textStyle }) => textStyle),
);

export const useTextColor = Scope.bindHook(
  createSelector(({ textColor }) => textColor),
);

export const useChannels = Scope.bindHook(createSelector(({ channels }) => channels));

// useChannelKeys returns the ordered channel keys, re-rendering only when the set or
// order of channels changes, not when an entry's display config is edited. Iterate the
// toolbar list off this and read each row via useChannelEntry.
export const useChannelKeys = Scope.bindHook(
  createSelector(
    ({ channels }) => channels.map((e) => e.channel),
    (a, b) => array.equal(a, b),
  ),
);

export interface ChannelEntryParams extends KeyParams {
  channel: channel.Key;
}

// useChannelEntry returns the entry for a single channel, or null when the channel has
// no entry. Structural sharing keeps the entry reference stable across dispatches that
// don't touch it, so editing one channel does not re-render the rows of the others.
export const useChannelEntry = Scope.bindHook(
  createSelector<log.ChannelEntry | null, ChannelEntryParams>(
    ({ channels }, { channel }) => channels.find((e) => e.channel === channel) ?? null,
  ),
);

export const useTimestampPrecision = Scope.bindHook(
  createSelector(({ timestampPrecision }) => timestampPrecision),
);

export const useIsHidingChannelNames = Scope.bindHook(
  createSelector(({ channelNamesHidden }) => channelNamesHidden),
);

export const useIsHidingTimestamps = Scope.bindHook(
  createSelector(({ timestampsHidden }) => timestampsHidden),
);

export const useTimeZone = Scope.bindHook(createSelector(({ timeZone }) => timeZone));

export const {
  useDispatch,
  useUndo: useUndoBase,
  useRedo: useRedoBase,
  useSingleDispatch: useSingleDispatchBase,
} = Flux.createDispatch<log.Key, log.Log, log.Action>({
  domain: (client) => client.logs,
});

export const useSingleDispatch = Scope.bindHook(useSingleDispatchBase);
export const useUndo = Scope.bindHook(useUndoBase);
export const useRedo = Scope.bindHook(useRedoBase);

export const { useUpdate: useDelete } = Flux.createUpdate<UseDeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.logs.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface CreateParams extends log.New {
  project: project.Key;
}

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, log.Log>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.logs.create(data, {
      renameIfTaken: true,
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

export interface RenameParams extends Pick<log.Log, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.logs.rename(key, name);
    return data;
  },
});
