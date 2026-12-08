// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";

/** The default of a JSON field of each number kind. */
export type NumberOptions =
  | Pick<icd.FloatJSONField, "type" | "default">
  | Pick<icd.IntegerJSONField, "type" | "default">
  | Pick<icd.UnsignedJSONField, "type" | "default">;

type Kind = NumberOptions["type"];

type DecimalKind = Exclude<Kind, "float">;

type Value = number | string;

const DECIMAL = /^-?[0-9]+$/;

const BOUNDS: Record<DecimalKind, [bigint, bigint]> = {
  integer: [-(2n ** 63n), 2n ** 63n - 1n],
  unsigned: [0n, 2n ** 64n - 1n],
};

const toFloat = (value: Value): number | null => {
  if (typeof value === "number") return value;
  if (!DECIMAL.test(value)) return null;
  const n = BigInt(value);
  const f = Number(n);
  return Number.isFinite(f) && BigInt(f) === n ? f : null;
};

const toDecimal = (value: Value, kind: DecimalKind): string | null => {
  if (typeof value === "number" ? !Number.isInteger(value) : !DECIMAL.test(value))
    return null;
  const n = BigInt(value);
  const [min, max] = BOUNDS[kind];
  return n >= min && n <= max ? n.toString() : null;
};

const carry = <V extends Value>(
  fill: Value | undefined,
  convert: (value: Value) => V | null,
): V | undefined => (fill == null ? undefined : (convert(fill) ?? undefined));

/**
 * @returns the default of field as a JSON field of kind. A default that kind holds
 * exactly carries over. On a field of kind, only a default that parses and does not fit
 * drops, so a half-typed one stays for the deploy check. A field that holds no number
 * starts with none.
 */
export const numberOptionsOf = (field: icd.JSONField, kind: Kind): NumberOptions =>
  field.type === "float" || field.type === "integer" || field.type === "unsigned"
    ? optionsOf(field.default, field.type, kind)
    : optionsOf(undefined, undefined, kind);

/**
 * @returns the default of field as a binary field of kind. It carries over as the
 * default of a JSON field does in numberOptionsOf.
 */
export const binaryOptionsOf = (field: icd.BinaryField, kind: Kind): NumberOptions =>
  optionsOf(field.default, field.kind, kind);

/** @returns fill, the default of a field of kind from, as options of kind. */
const optionsOf = (
  fill: Value | undefined,
  from: Kind | undefined,
  kind: Kind,
): NumberOptions => {
  if (kind === "float") return { type: kind, default: carry(fill, toFloat) };
  const toKind = (value: Value): string | null => {
    const v = toDecimal(value, kind);
    if (from !== kind || typeof value !== "string") return v;
    return v != null || !DECIMAL.test(value) ? value : null;
  };
  return { type: kind, default: carry(fill, toKind) };
};
