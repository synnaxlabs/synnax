// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { deep } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useRef } from "react";

import { Aether } from "@/aether";
import { status } from "@/status/aether";

const WorkerBridge = ({ children }: PropsWithChildren): ReactElement => {
  const add = Status.useAdder();
  // The worker keeps a short tail of what it reported, one status per key, and sends
  // the tail after each status. Main reads each push as it arrives, since one render
  // can follow a burst longer than the tail. Each status is forwarded once, even when
  // it replaces an earlier status with the same key, so trimming the tail never replays
  // one.
  const forwarded = useRef(new Map<string, Status.Status>());
  const [{ path }] = Aether.use({
    type: status.Aggregator.TYPE,
    schema: status.aggregatorStateZ,
    initialState: { statuses: [] },
    onAetherChange: ({ statuses }: status.AggregatorState) => {
      const next = new Map<string, Status.Status>();
      for (const stat of statuses) {
        next.set(stat.key, stat);
        if (!deep.equal(forwarded.current.get(stat.key), stat)) add(stat);
      }
      forwarded.current = next;
    },
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

/**
 * Props for {@link Aggregator}. `log` prints only main-thread errors. Errors on the
 * Aether worker print through its instrumentation.
 */
export interface AggregatorProps extends Status.AggregatorProps {}

/**
 * The lyra aggregator plus a bridge that forwards statuses reported on the Aether
 * worker thread. Mount one near the root of the app, inside the Aether provider.
 */
export const Aggregator = ({ children, ...rest }: AggregatorProps): ReactElement => (
  <Status.Aggregator {...rest}>
    <WorkerBridge>{children}</WorkerBridge>
  </Status.Aggregator>
);
