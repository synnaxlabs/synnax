// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { type json, payload } from "@synnaxlabs/x";

import { fillsOnRead } from "@/platform/icd/read";
import { meets } from "@/platform/icd/route";

/** A field of the documents of a shape, as a sample shows it. */
export interface Field extends Pick<
  json.InferredField,
  "pointer" | "kind" | "type" | "timeFormat" | "optional"
> {
  /** The JSON text of the value that every document holds, when they all hold one. */
  value?: string;
}

/** The documents of a source that hold the same fields, as a sample shows them. */
export interface Shape {
  fields: Field[];
  /**
   * The pointers of the containers that every document holds: arrays, and objects that
   * hold no field or container.
   */
  containers: string[];
  /**
   * The pointer of the field or container that only this shape holds. Absent for an
   * only shape.
   */
  present?: string;
}

/**
 * @returns shape as reuse reads it. A field gets its sample as its value when every
 * document holds that value, and a container stays when every document holds it.
 */
export const shapeOf = (shape: json.Shape): Shape => ({
  fields: shape.fields.map(
    ({ pointer, kind, type, timeFormat, optional, constant, sample }) => ({
      pointer,
      kind,
      type,
      timeFormat,
      optional,
      ...(constant ? { value: sample } : {}),
    }),
  ),
  containers: shape.containers
    .filter(({ optional }) => !optional)
    .map(({ pointer }) => pointer),
  present: shape.present,
});

/** A message that fits a shape. */
export interface Fit {
  message: icd.Message;
  /** The pointers of the fields of the shape that the message lacks. */
  missing: string[];
}

/** @returns whether field holds the values at pointer. */
export const covers = (field: icd.JSONField, pointer: string): boolean =>
  field.pointer === pointer ||
  (field.type === "json" && pointer.startsWith(`${field.pointer}/`));

/** @returns whether field reads the values of sampled. */
export const reads = (field: icd.JSONField, sampled: Field): boolean => {
  switch (field.type) {
    case "json":
      return true;
    case "string":
      return sampled.type === "string";
    case "float":
      return payload.isNumber(sampled.kind);
    case "integer":
      return sampled.kind === "integer" || sampled.kind === "unsigned";
    case "timestamp":
      return sampled.kind === "timestamp" && sampled.timeFormat === field.timeFormat;
    default:
      return sampled.kind === field.type;
  }
};

/** @returns whether rule takes every document of shape. */
const takes = (shape: Shape, rule?: icd.JSONMatch): boolean => {
  if (rule == null) return shape.present == null;
  const held = shape.fields.filter(({ optional }) => optional !== true);
  if (rule.type === "present")
    return [...held.map(({ pointer }) => pointer), ...shape.containers].some(
      (pointer) => pointer === rule.pointer || pointer.startsWith(`${rule.pointer}/`),
    );
  const value = held.find(({ pointer }) => pointer === rule.pointer)?.value;
  return value != null && meets(rule, JSON.parse(value));
};

/**
 * @returns how message fits shape, or nothing when it does not. A JSON message fits
 * when its match rule takes every document of the shape, each of its fields with no
 * default that a read fills is in every document, each of its fields reads the values
 * it holds, and it holds a field of the shape. It may lack fields of the shape.
 */
const fit = (shape: Shape, message: icd.Message): Fit | undefined => {
  const { payload } = message;
  if (payload.format !== "json" || !takes(shape, payload.match)) return undefined;
  for (const field of payload.fields) {
    const held = shape.fields.filter(({ pointer }) => covers(field, pointer));
    const everywhere = held.some(({ optional }) => optional !== true);
    if (!everywhere && !fillsOnRead(field)) return undefined;
    if (!held.every((sampled) => reads(field, sampled))) return undefined;
  }
  const missing = shape.fields
    .filter(({ pointer }) => !payload.fields.some((f) => covers(f, pointer)))
    .map(({ pointer }) => pointer);
  if (missing.length === shape.fields.length) return undefined;
  return { message, missing };
};

/** The messages of one ICD that fit the shapes of a source best. */
export interface Candidate {
  icd: icd.Key;
  /** The name of the ICD. */
  name: string;
  /**
   * The messages that fit each shape of the source best, by position. Two or more
   * messages tie.
   */
  fits: Fit[][];
}

/** The ICD that a source reads, and the fit of each of its shapes by position. */
export interface Reading {
  icd: icd.Key;
  /** The name of the ICD. */
  name: string;
  /** Absent for a shape that no message fits, or that two messages fit equally. */
  fits: (Fit | undefined)[];
}

/** The ICD messages that a source reads. */
export interface Result {
  /** Absent when no ICD fits, or when the best one ties. */
  reading?: Reading;
  /** The ICDs whose messages fit the source best, home first. Two or more tie. */
  candidates: Candidate[];
}

/** @returns how many fields of shape the message of a fit holds. */
const heldBy = (shape: Shape, { missing }: Fit): number =>
  shape.fields.length - missing.length;

/**
 * @returns how each of messages that fits shape fits it, best first: the one that holds
 * the most fields of shape.
 */
export const fitsOf = (shape: Shape, messages: icd.Message[]): Fit[] =>
  messages
    .flatMap((m) => fit(shape, m) ?? [])
    .sort((a, b) => heldBy(shape, b) - heldBy(shape, a));

/**
 * @returns the candidate of the messages of an ICD for shapes, and the count of fields
 * of shapes that they hold.
 */
const rank = (
  { key, name, messages }: Pick<icd.ICD, "key" | "name" | "messages">,
  shapes: Shape[],
): { candidate: Candidate; held: number } => {
  let held = 0;
  const fits = shapes.map((shape) => {
    const ranked = fitsOf(shape, messages);
    const [best] = ranked;
    if (best == null) return [];
    const top = heldBy(shape, best);
    held += top;
    return ranked.filter((f) => heldBy(shape, f) === top);
  });
  return { candidate: { icd: key, name, fits }, held };
};

/**
 * @returns the ICD messages that a source, such as a topic, reads. A source reads one
 * ICD: the one whose messages hold the most fields of the source, then home, the ICD
 * that most sources of the task read. It gives no reading when two ICDs still tie.
 * @param shapes - The shapes of the source, as a sample shows them.
 */
export const find = (
  shapes: Shape[],
  icds: Pick<icd.ICD, "key" | "name" | "messages">[],
  home?: icd.Key,
): Result => {
  const isHome = ({ candidate }: { candidate: Candidate }) =>
    candidate.icd === home ? 1 : 0;
  const ranked = icds
    .map((ic) => rank(ic, shapes))
    .filter(({ candidate }) => candidate.fits.some((f) => f.length > 0))
    .sort((a, b) => b.held - a.held || isHome(b) - isHome(a));
  const [first, second] = ranked;
  if (first == null) return { candidates: [] };
  const candidates = ranked
    .filter(({ held }) => held === first.held)
    .map(({ candidate }) => candidate);
  const tied = second?.held === first.held && isHome(first) === 0;
  if (tied) return { candidates };
  const { icd: key, name, fits } = first.candidate;
  const reading = {
    icd: key,
    name,
    fits: fits.map((f) => (f.length === 1 ? f[0] : undefined)),
  };
  return { reading, candidates };
};
