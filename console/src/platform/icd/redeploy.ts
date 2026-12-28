// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd, scale } from "@synnaxlabs/client";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";

import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

interface RedeployTooltipOptions {
  /** Whether an edit to the task's device also changes what the task deploys. */
  deploysDevice?: boolean;
  /** The scales that the task reads fields through. */
  scales?: scale.Key[];
}

const NO_SCALES: scale.Key[] = [];

/**
 * Returns the tooltip of Redeploy for a task that uses the ICDs of keys. An edit to one
 * of them changes what the task deploys, so the tooltip names each one, in the order of
 * keys. Returns undefined while the ICDs load, and for a task that deploys only its own
 * config.
 */
export const useRedeployTooltip = (
  keys: icd.Key[],
  { deploysDevice = false, scales = NO_SCALES }: RedeployTooltipOptions = {},
): string | undefined => {
  // The client returns the ICDs in the order of keys, each once.
  const { data } = PICD.useResultMultiple(keys.length === 0 ? null : { keys });
  const scaleParts = Scale.useRedeployParts(scales);
  const parts = deploysDevice ? ["its device"] : [];
  if (keys.length > 0) {
    if (data == null || data.length === 0) return undefined;
    const names = strings.naturalLanguageJoin(data.map(({ name }) => name));
    parts.push(`the ${data.length === 1 ? "ICD" : "ICDs"} ${names}`);
  }
  parts.push(...scaleParts);
  return parts.length === 0 ? undefined : Task.redeployTooltip(parts);
};
