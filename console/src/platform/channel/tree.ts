// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type Synnax } from "@synnaxlabs/client";

import { Tree } from "@/platform/tree";

/** Lists channels by the text that people read: the name, or the handle without one. */
export const BY_NAME: channel.Order = { field: "name", descending: false };

/** Returns a channel as a tree resource, with the name that people read. */
export const toTreeResource = (ch: channel.Channel): Tree.Resource =>
  Tree.toResource("channel")({ key: ch.key, name: channel.displayName(ch) });

/** Builds a source that lists the channels that match the query, by name. */
export const createTreeSource = <Q extends channel.RetrieveMultipleParams>(
  { channels }: Synnax,
  query: Q,
  toResource: (ch: channel.Channel) => Tree.Resource = toTreeResource,
  options?: Tree.CreateSourceOptions,
): Tree.Source =>
  Tree.createSource<Q, channel.Channel>(
    {
      retrieve: async (q) => await channels.retrieve(q),
      watch: (q) => channels.watch({ ...q, order: BY_NAME }),
    },
    query,
    toResource,
    options,
  );
