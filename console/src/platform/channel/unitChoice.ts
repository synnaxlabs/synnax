// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unit } from "@synnaxlabs/x";

/**
 * The samples that take another unit of a channel: only the new ones, or all of them,
 * which corrects a wrong unit.
 */
export type UnitChoice = "new" | "all";

/** The title of the list of the programs that each choice affects. */
export const UNIT_CHOICE_TITLES: Record<UnitChoice, string> = {
  new: "These automations, calculations, and tasks need attention:",
  all: "These automations, calculations, and tasks change:",
};

/** @returns whether Synnax cannot convert samples in next to the unit old. */
export const isUnitRefused = (old: string, next: string): boolean =>
  unit.find(next) != null && unit.Conversion.between(old, next) == null;
