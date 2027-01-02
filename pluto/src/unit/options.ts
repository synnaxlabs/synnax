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
 * @param sources - the units that some numbers are in, as text.
 * @returns the units that a number in one of the sources converts to, those of the
 * first source first. It has none for a source that names no unit that Synnax knows.
 */
export const options = (sources: readonly string[]): unit.Unit[] => {
  const kinds = new Set(sources.map((text) => unit.find(text)?.kind));
  return Array.from(kinds).flatMap((kind) => unit.UNITS.filter((u) => u.kind === kind));
};
