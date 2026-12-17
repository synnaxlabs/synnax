// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";

/**
 * Returns the tooltip of Redeploy for a task that uses the ICDs of keys. An edit to one
 * of them changes what the task deploys, so the tooltip names each one, in the order of
 * keys. Returns undefined for no ICD, and while the ICDs load.
 */
export const useRedeployTooltip = (keys: icd.Key[]): string | undefined => {
  // The client returns the ICDs in the order of keys, each once.
  const { data } = PICD.useResultMultiple(keys.length === 0 ? null : { keys });
  if (data == null || data.length === 0) return undefined;
  const names = strings.naturalLanguageJoin(data.map(({ name }) => name));
  const noun = data.length === 1 ? "ICD" : "ICDs";
  return `This task or the ${noun} ${names} changed since deploy. Redeploy to apply.`;
};
