// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ValidationError } from "@/errors";
import type { Pick } from "@/impact/client";
import type { Effect, UnitPick } from "@/impact/types.gen";
import { resource } from "@/resource";

/**
 * Returns the wire form of picks. Throws when two of them name one record.
 *
 * @internal
 */
export const wirePicks = (picks: Pick[] = []): Record<string, Effect> => {
  const byRecord: Record<string, Effect> = {};
  for (const { record, effect } of picks) {
    const key = resource.idToString(record);
    if (key in byRecord) throw new ValidationError(`two picks for the record ${key}`);
    byRecord[key] = effect;
  }
  return byRecord;
};

/**
 * Returns picks. Throws when two of them name one path.
 *
 * @internal
 */
export const onePerPath = <P extends UnitPick>(picks: P[] = []): P[] => {
  const paths = new Set<string>();
  for (const { path } of picks) {
    if (paths.has(path)) throw new ValidationError(`two picks for the path ${path}`);
    paths.add(path);
  }
  return picks;
};
