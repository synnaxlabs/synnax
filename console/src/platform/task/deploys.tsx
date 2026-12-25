// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { type PropsWithChildren, type ReactElement, useState } from "react";

export interface RunDeployParams {
  /** Deploys the task, and sends no start once the signal aborts. */
  deploy: (signal: AbortSignal) => Promise<void>;
  onError: (error: unknown) => void;
}

/** The deploys that run in this window and have not sent their start command yet. */
export interface Deploys {
  isActive: (key: task.Key) => boolean;
  /**
   * Runs a deploy of the task, unless one runs already: two at once would each create
   * the channels of the task. Resolves once the deploy ends, and never rejects.
   */
  run: (key: task.Key, params: RunDeployParams) => Promise<void>;
  /** Keeps the active deploy of the task, if there is one, from starting the task. */
  cancel: (key: task.Key) => void;
}

const [Context, useContext] = context.create<Deploys>({
  displayName: "Task.DeploysContext",
  providerName: "Task.RegistryProvider",
});

export const useDeploys = (): Deploys => useContext("Task.useDeploys");

type Active = ReadonlyMap<task.Key, AbortController>;

const NONE: Active = new Map();

export const DeploysProvider = ({ children }: PropsWithChildren): ReactElement => {
  const [active, setActive] = useState(NONE);
  const run = async (
    key: task.Key,
    { deploy, onError }: RunDeployParams,
  ): Promise<void> => {
    if (active.has(key)) return;
    const controller = new AbortController();
    setActive((prev) => new Map(prev).set(key, controller));
    try {
      await deploy(controller.signal);
    } catch (e) {
      onError(e);
    }
    setActive((prev) => new Map([...prev].filter(([k]) => k !== key)));
  };
  const deploys: Deploys = {
    isActive: (key) => active.has(key),
    run,
    cancel: (key) => active.get(key)?.abort(),
  };
  return <Context value={deploys}>{children}</Context>;
};
