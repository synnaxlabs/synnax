// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

const [Provider, useContext] = context.create<ReadonlySet<string>>({
  defaultValue: new Set(),
  displayName: "CoilHosts",
});

export const CoilHostsProvider = Provider;

export const useHasCoil = (key?: string): boolean => {
  const hosts = useContext();
  return key != null && hosts.has(key);
};
