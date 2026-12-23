// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import type { Core } from "@/core";
import type { Bridge } from "@/native/bridge";

interface ContextValue {
  bridge: Bridge;
  core: Core.Snapshot;
}

const [Context, useContext] = context.create<ContextValue>({
  displayName: "Native.Context",
  providerName: "Native.Provider",
});

export interface ProviderProps extends PropsWithChildren {
  bridge: Bridge;
}

/** Connects its children to the native side, and renders them once it has a state. */
export const Provider = ({ bridge, children }: ProviderProps): ReactElement | null => {
  const [core, setCore] = useState<Core.Snapshot | null>(null);
  useEffect(() => bridge.watchCore(setCore), [bridge]);
  if (core == null) return null;
  return <Context value={{ bridge, core }}>{children}</Context>;
};

/** @returns the native side of the tool. */
export const useBridge = (): Bridge => useContext("Native.useBridge").bridge;

/** @returns the current state of the Core. */
export const useCore = (): Core.Snapshot => useContext("Native.useCore").core;
