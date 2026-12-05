// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { json } from "@synnaxlabs/x";

import type { HeldMessage } from "@/feature/mqtt/task/types";
import { ICD } from "@/platform/icd";

/**
 * The message that the user chose for the documents of each shape of a topic, by shape
 * key, latest last. Null chooses a new message.
 */
export type Choices = Map<string, icd.MessageKey | null>;

/** The ICDs whose held messages the new documents of a topic can read. */
export interface Candidates {
  icds: Pick<icd.ICD, "key" | "name" | "messages">[];
  /** The ICD that the most entries of the task read. */
  home?: icd.Key;
}

/** What the documents of a shape of a new topic read, as the choices decide. */
export interface Resolved {
  /** The ICD of the topic. Absent, the ICD that the most entries read. */
  icd?: icd.Key;
  /** The held message that the shape reads. Absent, a new message in icd. */
  option?: ICD.Reuse.Option;
  /** The position of the shape whose choice moved the topic off this shape's choice. */
  movedWith?: number;
  /** The count of held messages in icd that fit the shape equally. */
  tied: number;
}

/** The held messages that the new documents of each shape of a topic read. */
export interface Reading {
  /** The messages that each shape can read, by position, best first in each ICD. */
  options: ICD.Reuse.Option[][];
  /** What each shape reads, by position. */
  resolved: Resolved[];
}

/** The message that the documents of a shape read. */
export interface Target {
  icd: icd.Key;
  /** The held message. Absent, a new message in icd. */
  fit?: ICD.Reuse.Fit;
}

const pointersOf = ({ fields }: { fields: { pointer: string }[] }): string[] =>
  fields.map(({ pointer }) => pointer);

const isBlocked = ({ split, matches }: ICD.Route<unknown>): boolean =>
  split != null || matches != null;

/**
 * @returns whether the match rule of message takes no document of shape. A topic reads
 * its messages in order, so a held message that one shape reads must not take the
 * documents of another.
 */
const takesNone = (shape: json.Shape, message: icd.Message): boolean => {
  const match = message.payload.format === "json" ? message.payload.match : undefined;
  const route = ICD.route(
    shape,
    [{ match, fields: ICD.jsonFields(message) }],
    pointersOf,
  );
  return route.message == null && route.split == null;
};

/**
 * @returns the held messages that the documents of each of shapes, the shapes of a new
 * topic, read. The topic reads one ICD: that of the message that a shape chose last,
 * else the one that fits best. A shape with no choice in that ICD reads the message
 * that fits it best there, unless two fit equally.
 * @param stored - The keys of the messages that the device stores channels for at the
 * topic.
 */
export const findReading = (
  shapes: json.Shape[],
  stored: ReadonlySet<icd.MessageKey>,
  { icds, home }: Candidates,
  choices: Choices,
): Reading => {
  const source = { shapes: shapes.map((s) => ICD.Reuse.shapeOf(s)), stored };
  const { reading, candidates } = ICD.Reuse.find(source, icds, home);
  const reusable = (i: number, message: icd.Message): boolean =>
    ICD.Reuse.isReusable(shapes[i], ICD.jsonFields(message)) &&
    shapes.every((other, j) => j === i || takesNone(other, message));
  const keys = reading == null ? candidates.map(({ icd: k }) => k) : [reading.icd];
  const listed = icds.filter(({ key }) => keys.includes(key));
  const options = shapes.map((_, i) =>
    listed.flatMap(({ key, name, messages }) =>
      ICD.Reuse.fitsOf(source.shapes[i], messages, stored)
        .filter(({ message }) => reusable(i, message))
        .map((fit) => ({ icd: key, name, fit })),
    ),
  );
  const order = [...choices.keys()];
  const chosen = shapes
    .flatMap((shape, i) => {
      const key = json.shapeKey(shape);
      const choice = choices.get(key);
      const option = options[i].find(({ fit }) => fit.message.key === choice);
      return option == null ? [] : [{ i, option, at: order.indexOf(key) }];
    })
    .sort((a, b) => b.at - a.at);
  const setter = chosen.at(0);
  const icdKey = setter?.option.icd ?? reading?.icd;
  const resolved = shapes.map((shape, i): Resolved => {
    const tied = candidates
      .filter(({ icd: k }) => icdKey == null || k === icdKey)
      .flatMap(({ fits }) => fits[i] ?? [])
      .filter(({ message }) => reusable(i, message));
    const next: Resolved = { icd: icdKey, tied: tied.length };
    if (choices.get(json.shapeKey(shape)) === null) return next;
    const own = chosen.find((c) => c.i === i);
    if (own != null && own.option.icd === icdKey)
      return { ...next, option: own.option };
    if (own != null && setter != null) next.movedWith = setter.i;
    const candidate = candidates.find(({ icd: k }) => k === icdKey);
    if (candidate != null && tied.length === 1)
      next.option = { icd: candidate.icd, name: candidate.name, fit: tied[0] };
    return next;
  });
  return { options, resolved };
};

/** A topic that the task reads. */
export interface HeldTopic {
  /** The ICD of the messages that the topic reads. */
  icd: Pick<icd.ICD, "key" | "name" | "messages">;
  /** The messages that the topic reads, in order. */
  messages: HeldMessage[];
}

/**
 * @returns whether the documents of shapes[i], which go to no message of reads, can
 * read message after reads. The Core must then give message the documents of shapes[i],
 * and give the documents of each other shape what it gives them now.
 */
const isKindReusable = (
  shapes: json.Shape[],
  i: number,
  message: icd.Message,
  reads: HeldMessage[],
): boolean => {
  const { payload } = message;
  if (payload.format !== "json") return false;
  const appended = { match: payload.match, fields: payload.fields };
  const after = [...reads, appended];
  return shapes.every((shape, j) => {
    const next = ICD.route(shape, after, pointersOf);
    if (j === i) return !isBlocked(next) && next.message === appended;
    const now = ICD.route(shape, reads, pointersOf);
    return isBlocked(next) === isBlocked(now) && next.message === now.message;
  });
};

/**
 * @returns the held messages that the documents of each new kind of a topic that the
 * task reads can read. A shape is a new kind when the Core gives its documents no
 * message of the topic. Its documents can read a message of the ICD of the topic that
 * the topic does not read, when the message would take them and no other documents. A
 * kind reads its choice, else the message that fits it best, unless two fit equally.
 * @param stored - The keys of the messages that the device stores channels for at the
 * topic.
 */
export const findKinds = (
  shapes: json.Shape[],
  stored: ReadonlySet<icd.MessageKey>,
  { icd: held, messages: reads }: HeldTopic,
  choices: Choices,
): Reading => {
  const fits = shapes.map((shape, i): ICD.Reuse.Fits => {
    const now = ICD.route(shape, reads, pointersOf);
    if (now.message != null || isBlocked(now)) return { options: [], tied: 0 };
    const messages = held.messages.filter(
      (m) =>
        isKindReusable(shapes, i, m, reads) &&
        ICD.Reuse.isReusable(shape, ICD.jsonFields(m)),
    );
    const source = { shapes: [ICD.Reuse.shapeOf(shape)], stored };
    const tied = ICD.Reuse.find(source, [{ ...held, messages }]).candidates.at(0)
      ?.fits[0].length;
    const options = ICD.Reuse.fitsOf(source.shapes[0], messages, stored).map((fit) => ({
      icd: held.key,
      name: held.name,
      fit,
    }));
    return { options, best: tied === 1 ? options[0] : undefined, tied: tied ?? 0 };
  });
  return {
    options: fits.map(({ options }) => options),
    resolved: shapes.map((shape, i) => ({
      icd: held.key,
      option: ICD.Reuse.chosenOf(fits[i], choices.get(json.shapeKey(shape))),
      tied: fits[i].tied,
    })),
  };
};

/**
 * @returns the target of each shape of a new topic, by shape key, or undefined when no
 * picked shape reads a held message. Then each reads a new message in the ICD that the
 * most entries read.
 * @param picked - Whether the user picked values of the shape.
 */
export const targetsOf = (
  shapes: json.Shape[],
  { resolved }: Reading,
  picked: (shape: string) => boolean,
): Map<string, Target> | undefined => {
  const reuses = resolved.some(
    ({ option }, i) => option != null && picked(json.shapeKey(shapes[i])),
  );
  if (!reuses) return undefined;
  return new Map(
    shapes.flatMap((shape, i): [string, Target][] => {
      const { icd: key, option } = resolved[i];
      if (key == null) return [];
      return [[json.shapeKey(shape), { icd: key, fit: option?.fit }]];
    }),
  );
};
