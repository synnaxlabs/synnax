// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import type { json } from "@synnaxlabs/x";

import {
  covers,
  find,
  type Fit,
  fitsOf,
  reads,
  shapeOf,
} from "@/platform/icd/reuse/reuse";

/** A held message of an ICD, and how it fits a shape. */
export interface HeldFit extends Fit {
  icd: icd.Key;
}

/** A held message that the documents of a shape can read or send. */
export interface Option {
  icd: icd.Key;
  /** The name of the ICD. */
  name: string;
  fit: Fit;
}

/** The held messages that the documents of a shape can read or send. */
export interface Fits {
  /** Best first. */
  options: Option[];
  /** The option that fits best. Absent when none fits, or when two tie. */
  best?: Option;
  /** The count of options that tie for best. */
  tied: number;
}

/**
 * @returns whether the new documents of shape can read a message of fields. They cannot
 * when a field holds a field of the shape but cannot read its values, or holds the
 * timestamp of the shape in a field of another type.
 */
export const isReusable = (shape: json.Shape, fields: icd.JSONField[]): boolean => {
  const stamp = shape.fields.find(({ pointer }) => pointer === shape.index);
  return shape.fields.every((f) =>
    fields.every((h) => {
      if (!covers(h, f.pointer)) return true;
      if (f === stamp && h.pointer === f.pointer && h.type !== "timestamp")
        return false;
      return reads(h, f);
    }),
  );
};

const NO_STORED: ReadonlySet<icd.MessageKey> = new Set();

/**
 * @returns the held messages that a topic picked whole can send for shape: those of the
 * ICD that fits it best, else of each ICD that ties for it, best first in each ICD. A
 * message that lacks a field of shape fits only when the user can edit its ICD.
 */
export const findWhole = (
  shape: json.Shape,
  icds: Pick<icd.ICD, "key" | "name" | "messages">[],
  editable: (key: icd.Key) => boolean,
  home?: icd.Key,
): Fits => {
  // A target sends one shape, so its message needs no rule that tells shapes apart.
  const sent = { ...shapeOf(shape), present: undefined };
  const source = { shapes: [sent], stored: NO_STORED };
  const { reading, candidates } = find(source, icds, home);
  const keys = reading == null ? candidates.map(({ icd: k }) => k) : [reading.icd];
  const options = icds
    .filter(({ key }) => keys.includes(key))
    .flatMap(({ key, name, messages }) =>
      fitsOf(sent, messages, NO_STORED)
        .filter(({ missing }) => missing.length === 0 || editable(key))
        .map((fit) => ({ icd: key, name, fit })),
    );
  const best = reading?.fits[0];
  const tied = candidates
    .filter(({ icd: k }) => keys.includes(k))
    .flatMap(({ fits }) => fits[0] ?? []).length;
  return {
    options,
    best:
      best == null
        ? undefined
        : options.find(({ fit }) => fit.message.key === best.message.key),
    tied,
  };
};

/** @returns the option that choice picks, else the best. A null choice picks none. */
export const chosenOf = (
  { options, best }: Fits,
  choice: icd.MessageKey | null | undefined,
): Option | undefined =>
  choice === null
    ? undefined
    : (options.find(({ fit }) => fit.message.key === choice) ?? best);

/** The note on a shape while a search for the ICDs of its stored messages runs. */
export const SEARCHING = "Finding messages";

/** @returns a note on a shape that n messages fit equally, when two or more do. */
export const fitsNote = (n: number): string | undefined =>
  n < 2 ? undefined : `Fits ${n} messages`;
