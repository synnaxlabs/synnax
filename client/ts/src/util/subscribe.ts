// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { destructor, record, state } from "@synnaxlabs/x";

import type { query } from "@/query";

/** Calls handler with the key of each delete that reaches the table. */
export const onDelete = <K extends record.Key, V extends state.State>(
  table: query.Table<K, V>,
  handler: (key: K) => void,
): destructor.Destructor =>
  table.subscribe((event) => {
    if (event.variant === "delete") handler(event.key);
  });

/**
 * Calls handler with each value set in the table, with where the set came from and
 * whether the value is new to the table.
 */
export const onSet = <K extends record.Key, V extends state.State>(
  table: query.Table<K, V>,
  handler: (value: V, origin: query.SetOrigin, added: boolean) => void,
): destructor.Destructor =>
  table.subscribe((event) => {
    if (event.variant === "set")
      handler(event.value, event.origin, event.added === true);
  });
