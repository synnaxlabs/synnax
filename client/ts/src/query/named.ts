// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { narrow, type record } from "@synnaxlabs/x";

/** A reference to a shared record, such as a named color, by its key. */
export interface NamedRef {
  type: "named";
  key: string;
}

const isNamedRef = (value: record.Unknown): value is record.Unknown & NamedRef =>
  value.type === "named" && typeof value.key === "string";

/**
 * Replaces each named reference in value with what map returns for it.
 * @param map - Returns the reference itself to leave it, or undefined to take it out.
 * @returns value itself when map leaves every reference, and a copy otherwise.
 */
export const mapNamed = <T>(value: T, map: (ref: NamedRef) => unknown): T => {
  if (Array.isArray(value)) {
    const next = value.map((v: unknown) => mapNamed(v, map));
    return next.some((v, i) => v !== value[i]) ? (next as T) : value;
  }
  if (!narrow.isPlainObject(value)) return value;
  if (isNamedRef(value)) return map(value) as T;
  let next: record.Unknown | undefined;
  for (const [field, v] of Object.entries(value)) {
    const mapped: unknown = mapNamed(v, map);
    if (mapped !== v) (next ??= { ...value })[field] = mapped;
  }
  return next == null ? value : (next as T);
};
