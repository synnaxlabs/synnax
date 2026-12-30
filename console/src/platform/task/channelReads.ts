// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, query } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Channel, type Flux, Synnax } from "@synnaxlabs/pluto";
import { array, type state, strings } from "@synnaxlabs/x";
import { useRef, useSyncExternalStore } from "react";

import { isMissing } from "@/platform/task/ChannelState";

/**
 * @returns why a read of a channel failed, or undefined when it did not fail or the
 * channel is gone.
 */
export const readFailure = <Data extends state.State>(
  result: Flux.Result<Data>,
): string | undefined => {
  if (result.variant !== "error" || isMissing(result)) return undefined;
  const { error } = result.status.details;
  const { message } = error.cause instanceof Error ? error.cause : error;
  return `Could not read the channel. ${strings.completeSentence(message)}`;
};

/** @returns why the read of the channel failed. A key of 0 stands for no channel. */
export const useReadFailure = (key: channel.Key): string | undefined =>
  readFailure(Channel.useResultName(key === 0 ? null : { key }));

/** The read of the channels of a list, which one request makes. */
export interface ChannelReads {
  /** The channels that the client does not hold yet. */
  unread: channel.Key[];
  /** The request. */
  request?: ReturnType<typeof query.keysRequest<channel.Key>>;
  /** Why the request failed. */
  failure?: string;
}

const NONE: ChannelReads = { unread: [] };

const [Context, useReads] = context.create<ChannelReads>({
  displayName: "Task.ChannelReadsContext",
  defaultValue: NONE,
});

export { Context as ChannelReadsContext };

/** @returns the keys that the client holds no channel for, deleted ones left out. */
const useUnread = (keys: channel.Key[]): channel.Key[] => {
  const client = Synnax.use();
  const held = useRef<channel.Key[]>([]);
  return useSyncExternalStore(
    (notify) => client?.channels.store.subscribeBatch(notify) ?? (() => {}),
    () => {
      const next = keys.filter(
        (key) => client?.channels.watch({ key }).getCached() === undefined,
      );
      if (!array.equal(next, held.current)) held.current = next;
      return held.current;
    },
  );
};

/** Reads the channels with one request, or with none when the client holds them. */
export const useChannelReads = (channels: channel.Key[]): ChannelReads => {
  const keys = Array.from(new Set(channels));
  const request = query.keysRequest(keys);
  const result = Channel.useResultMultiple(keys.length === 0 ? null : request);
  const unread = useUnread(keys);
  if (result.variant !== "loading" && result.variant !== "error") return NONE;
  return { unread, request, failure: readFailure(result) };
};

/**
 * Reads the name of a channel. In a list that reads its channels together, it waits for
 * that request and shares its failure. A key of 0 stands for no channel.
 */
export const useChannelRead = (
  key: channel.Key,
): { result: Flux.Result<string>; failure?: string } => {
  const { unread, request, failure } = useReads();
  const isShared = unread.includes(key);
  // Each new mount asks again for a request that failed, so a row that scrolls into
  // view tries again.
  Channel.useResultMultiple(isShared && request != null ? request : null);
  const result = Channel.useResultName(isShared || key === 0 ? null : { key });
  return { result, failure: isShared ? failure : readFailure(result) };
};
