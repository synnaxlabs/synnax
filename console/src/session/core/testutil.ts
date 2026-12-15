// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { testCoreAddress } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";

import { type Core, SLICE_NAME } from "@/session/core/slice";
import type { ConsolePreloadedState } from "@/testutil";

/** Connection parameters for the local test core every live-core spec runs against. */
export const CONNECTION_PARAMS: Omit<Core, "key" | "name"> = {
  ...testCoreAddress(),
  username: "synnax",
  password: "seldon",
  insecure: true,
  cnsa2: false,
};

/** The keychain account that holds the token of a Core. */
export const keychainAccount = ({ host, port, key, username }: Core): string =>
  `http://${encodeURIComponent(username)}@${host}:${port}#${key}`;

/**
 * A Core that has already connected, so it caches a cluster key and links to it can be
 * copied. Pass `clusterKey: undefined` for one that never has.
 */
export const createCore = (name: string, overrides: Partial<Core> = {}): Core => ({
  key: uuid.create(),
  name,
  clusterKey: uuid.create(),
  ...CONNECTION_PARAMS,
  ...overrides,
});

export const createCoreState = (
  cores: Core[],
  selected?: string,
): ConsolePreloadedState => ({
  [SLICE_NAME]: {
    version: 0,
    selected,
    cores: Object.fromEntries(cores.map((c) => [c.key, c])),
    order: cores.map((c) => c.key),
  },
});
