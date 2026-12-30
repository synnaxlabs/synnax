// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { Scale } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";

import { Task } from "@/platform/task";

/**
 * Names the scales of keys for the tooltip of Redeploy, since an edit to one of them
 * changes what the task deploys. Returns nothing for no scale.
 */
export const useRedeployParts = (keys: scale.Key[]): string[] => {
  const used = unique.unique(keys);
  const only = used.length === 1 ? used[0] : undefined;
  const { data } = Scale.useResult(only == null ? null : { key: only });
  if (used.length === 0) return [];
  return [data == null ? "a scale it uses" : `the scale ${data.name}`];
};

interface RedeployTooltipOptions {
  /** Whether an edit to the task's device also changes what the task deploys. */
  deploysDevice?: boolean;
}

/** Returns the tooltip of Redeploy for a task that uses the scales of keys. */
export const useRedeployTooltip = (
  keys: scale.Key[],
  { deploysDevice = false }: RedeployTooltipOptions = {},
): string => {
  const parts = useRedeployParts(keys);
  return Task.redeployTooltip(deploysDevice ? ["its device", ...parts] : parts);
};
