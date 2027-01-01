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

/** What a document holds in place of a named reference to a record. */
export interface Inline {
  /** Replaces the reference. */
  value: record.Unknown;
  /** The project whose documents can refer to the record, or undefined for all. */
  project: string | undefined;
}

/** What replaces each named reference in a copy, by the key of the record. */
export type Inlines = Record<string, record.Unknown>;

/** Carries the named references in a value from one document to another. */
export interface References {
  /**
   * @returns what replaces each named reference in value, for a copy to carry. Leaves
   * out the records that this client does not hold.
   */
  inlinesIn: (value: unknown) => Inlines;
  /**
   * Returns value as a document of the project can hold it. A reference that the
   * document cannot hold, as to a deleted record or to one of another project or Core,
   * becomes the last value of the record. It goes when no value is known. Asks the Core
   * for the records that this client does not hold.
   * @param project - The project of the document, or undefined when it has none.
   * @param inlines - What the copy carries, for records that the Core does not give.
   * See {@link References.inlinesIn}.
   * @returns value itself when the document can hold all of it, and a copy otherwise.
   */
  fit: <T>(value: T, project?: string, inlines?: Inlines) => Promise<T>;
}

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
