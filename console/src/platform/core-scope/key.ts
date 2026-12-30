// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const PREFIX = "core/";

/** Returns the key that shows a record of a linked Core beside the records here. */
export const createKey = (core: string, key: string): string =>
  `${PREFIX}${core}/${key}`;

/** Returns the cluster key of the linked Core that a key names, or null for none. */
export const coreOf = (key: string): string | null =>
  key.startsWith(PREFIX)
    ? key.slice(PREFIX.length, key.indexOf("/", PREFIX.length))
    : null;

/** Returns the key that the record has on its own Core. */
export const stripKey = (key: string): string =>
  key.startsWith(PREFIX) ? key.slice(key.indexOf("/", PREFIX.length) + 1) : key;
