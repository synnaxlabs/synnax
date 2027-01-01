// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc } from "@synnaxlabs/client";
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

/**
 * @returns what the moves of new samples to other units do to the numbers that programs
 * and screens show. Samples with no unit keep theirs.
 */
export const describeNumbers = (moves: Pick<arc.UnitMove, "old" | "new">[]): string => {
  const refused = moves.find(
    (move) => move.new !== "" && unit.Conversion.between(move.old, move.new) == null,
  );
  return refused == null
    ? "Automations, calculations, and screens keep their numbers."
    : `Synnax cannot convert ${refused.new} to ${refused.old}.`;
};
