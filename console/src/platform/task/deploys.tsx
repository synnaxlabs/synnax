// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status, task } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import type { TimeStamp } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

/** A deploy that failed before the task took its start command. */
export interface DeployFailure {
  error: unknown;
  status: status.Status;
  /** The time of the task status when the deploy failed. Absent for no status. */
  taskStatusTime?: TimeStamp;
  /** The hash of the config that the deploy tried. */
  configHash: string;
}

/**
 * @returns whether the task still has the status and the config that it had when its
 * deploy failed.
 */
export const isFailureCurrent = (
  { taskStatusTime, configHash }: DeployFailure,
  task: Pick<task.Payload, "configHash" | "status">,
): boolean =>
  taskStatusTime?.valueOf() === task.status?.time.valueOf() &&
  configHash === task.configHash;

export interface RunDeployParams {
  /** Deploys the task, and sends no start once the signal aborts. */
  deploy: (signal: AbortSignal) => Promise<void>;
  /** Reports the error, and returns the failure to keep for the task. */
  onError: (error: unknown) => DeployFailure;
}

/**
 * The deploys that run in this window and have not sent their start command yet, and
 * the last failure of each task.
 */
export interface Deploys {
  isActive: (key: task.Key) => boolean;
  /** Returns why the last deploy of the task failed, until the next one starts. */
  failureOf: (key: task.Key) => DeployFailure | undefined;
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

type Failures = ReadonlyMap<task.Key, DeployFailure>;

const NO_ACTIVE: Active = new Map();
const NO_FAILURES: Failures = new Map();

const without = <V,>(
  map: ReadonlyMap<task.Key, V>,
  key: task.Key,
): ReadonlyMap<task.Key, V> => new Map([...map].filter(([k]) => k !== key));

export const DeploysProvider = ({ children }: PropsWithChildren): ReactElement => {
  const [active, setActive] = useState(NO_ACTIVE);
  const [failures, setFailures] = useState(NO_FAILURES);
  const run = async (
    key: task.Key,
    { deploy, onError }: RunDeployParams,
  ): Promise<void> => {
    if (active.has(key)) return;
    const controller = new AbortController();
    setActive((prev) => new Map(prev).set(key, controller));
    setFailures((prev) => without(prev, key));
    try {
      await deploy(controller.signal);
    } catch (e) {
      const failure = onError(e);
      setFailures((prev) => new Map(prev).set(key, failure));
    }
    setActive((prev) => without(prev, key));
  };
  const deploys: Deploys = {
    isActive: (key) => active.has(key),
    failureOf: (key) => failures.get(key),
    run,
    cancel: (key) => active.get(key)?.abort(),
  };
  return <Context value={deploys}>{children}</Context>;
};
