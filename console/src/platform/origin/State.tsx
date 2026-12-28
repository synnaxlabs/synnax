// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useNow } from "@synnaxlabs/lyra/hooks";
import type { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Core, LinkState } from "@/platform/origin/cores";
import { formatWhen } from "@/platform/origin/when";

const STATE_TEXT: Record<LinkState, string> = {
  connected: "Connected",
  disconnected: "Not connected",
  shut_down: "Shut down",
};

export const useMinute = () => useNow((now) => now.add(TimeSpan.seconds(5)));

export const variantOf = ({ problem, state }: Core): Status.Variant =>
  problem?.variant ?? (state === "shut_down" ? "disabled" : "success");

interface StateProps {
  core: Core;
  /** Says nothing about a Core that is on and has no problem. */
  quiet?: boolean;
}

/** The worst problem of a Core and its start, or its state when it has none. */
export const State = ({ core, quiet = false }: StateProps): ReactElement | null => {
  const now = useMinute();
  const { problem, state, since } = core;
  if (problem != null)
    return (
      <Text.Text level="small" status={problem.variant} overflow="fade">
        {problem.text} since {formatWhen(problem.since, now)}
      </Text.Text>
    );
  if (state === "connected" && quiet) return null;
  return (
    <Text.Text level="small" color={9} overflow="fade">
      {STATE_TEXT[state]}
      {state === "shut_down" && ` since ${formatWhen(since, now)}`}
    </Text.Text>
  );
};
