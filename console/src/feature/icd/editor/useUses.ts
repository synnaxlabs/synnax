// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { ICD } from "@synnaxlabs/pluto";

import type { UsedBy } from "@/platform/used-by";

/**
 * Returns the tasks that use the ICD and that the caller can read, or undefined while
 * they load or after their read fails.
 */
export const useUses = (key: icd.Key): UsedBy.Use[] | undefined =>
  ICD.useResult({ key, includeUses: true }).data?.uses?.map((id) => ({ id }));
