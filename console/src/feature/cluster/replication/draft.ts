// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, type replication, resource } from "@synnaxlabs/client";

import { type Choice, NOTHING } from "@/feature/cluster/replication/choice";
import { findItem, type Item, type Shared } from "@/feature/cluster/replication/tree";

type Policy = replication.policy.Policy;
type Source = replication.policy.Source;

/** What each Core that sends is asked for, by the key of its cluster. */
export type ByCore<V> = ReadonlyMap<string, V>;

export const EVERYTHING: Choice = { everything: true, targets: [], except: [] };

/** A policy while a person makes or changes it, in the form in which it is stored. */
export interface Draft {
  /** Whether a person chose every Core, also ones that are linked later. */
  isEvery: boolean;
  /** The keys of the clusters to copy from, when a person chose some. */
  from: readonly string[];
  /** The keys of the clusters that get the copies. */
  to: readonly string[];
  /**
   * What is copied from each Core. It also holds Cores that are taken out again, so
   * that one that comes back has what it had.
   */
  choices: ByCore<Choice>;
  samples: replication.Samples;
}

export const isNothing = ({ everything, targets }: Choice): boolean =>
  !everything && targets.length === 0;

const choiceOf = ({ everything, targets, except }: Source): Choice => ({
  everything,
  targets,
  except,
});

/** @returns the draft of a new policy on the given Core. */
export const createDraft = (to: string): Draft => ({
  isEvery: true,
  from: [],
  to: [to],
  choices: new Map(),
  samples: { type: "all" },
});

/** @returns the draft that changes a policy on the given Core. */
export const draftOf = (policy: Policy, to: string): Draft => ({
  isEvery: policy.every,
  from: policy.cores.map(({ core }) => core),
  to: [to],
  choices: new Map(policy.cores.map((source) => [source.core, choiceOf(source)])),
  samples: policy.samples,
});

/** @returns the clusters that a draft copies from, out of the ones that can send. */
export const sendersOf = (
  { isEvery, from }: Draft,
  available: readonly string[],
): string[] =>
  // One that was named stays, also when no link leads to it now.
  isEvery ? [...new Set([...available, ...from])] : [...from];

/**
 * @returns what a Core that joins gets: each line that all the others have, and each
 * exception that all of them make. A line on which they differ stays out.
 */
const adopt = (
  lines: readonly Shared[],
  choices: ByCore<Choice>,
  core: string,
): Choice => {
  const others = [...choices];
  if (others.length === 0 || others.every(([, choice]) => isNothing(choice)))
    return NOTHING;
  const sets = new Map(
    others.map(([key, { targets, except }]) => [
      key,
      {
        targets: new Set(targets.map(({ type, key }) => `${type}:${key}`)),
        except: new Set(except.map(({ type, key }) => `${type}:${key}`)),
      },
    ]),
  );
  const everything = others.every(([, choice]) => choice.everything);
  const next: Choice = { everything, targets: [], except: [] };
  const visit = ({ on, items }: Shared): void => {
    const own = on.get(core);
    if (own == null) return;
    const holders = others.filter(([key]) => on.has(key));
    const all = (list: "targets" | "except"): boolean =>
      holders.length > 0 &&
      holders.every(([key]) => sets.get(key)?.[list].has(on.get(key)?.key ?? ""));
    if (all("targets")) next.targets.push(own.id);
    else if (all("except")) next.except.push(own.id);
    items.forEach(visit);
  };
  lines.forEach(visit);
  return isNothing(next) ? NOTHING : next;
};

/**
 * @returns what each Core that sends is asked for. One that a person has not touched
 * goes with the others, and with a policy for every Core it sends everything.
 * @param wasEvery - Whether the draft changes a policy that copies from every Core.
 */
export const choicesOf = (
  { choices }: Draft,
  senders: readonly string[],
  lines: readonly Shared[],
  wasEvery: boolean,
): Map<string, Choice> => {
  const touched = new Map<string, Choice>();
  senders.forEach((core) => {
    const choice = choices.get(core);
    if (choice != null) touched.set(core, choice);
  });
  return new Map(
    senders.map((core) => [
      core,
      touched.get(core) ?? (wasEvery ? EVERYTHING : adopt(lines, touched, core)),
    ]),
  );
};

/** @returns the targets and exceptions of a choice that its Core does not have. */
export const goneFrom = (choice: Choice, tree: readonly Item[]): resource.ID[] => {
  const known = new Set<string>();
  const visit = ({ id, items }: Item): void => {
    known.add(resource.idToString(id));
    items.forEach(visit);
  };
  tree.forEach(visit);
  return [...choice.targets, ...choice.except].filter(
    (id) => !known.has(resource.idToString(id)),
  );
};

/** @returns the choice without the given targets and exceptions. */
export const without = (choice: Choice, ids: readonly resource.ID[]): Choice => {
  const keys = new Set(ids.map((id) => resource.idToString(id)));
  const keep = (id: resource.ID): boolean => !keys.has(resource.idToString(id));
  return {
    ...choice,
    targets: choice.targets.filter(keep),
    except: choice.except.filter(keep),
  };
};

/** @returns what a draft does for a Core that does not answer, as a sentence. */
export const awayText = ({ everything, targets }: Choice): string => {
  if (everything) return "It sends everything.";
  return targets.length > 0
    ? "It keeps its part of this policy."
    : "It is not part of this policy.";
};

/** What a policy stores of a draft. */
export interface Stored extends Pick<Policy, "every" | "cores"> {}

/**
 * @returns what the draft stores on the Core that gets the copies. It names each Core
 * when a person left one out, or chose only parts, as a Core that is linked later has
 * none of them.
 */
export const storedOf = (
  choices: ByCore<Choice>,
  isEvery: boolean,
  to: string,
): Stored => {
  const sources = [...choices].filter(([core]) => core !== to);
  const every =
    isEvery &&
    sources.some(([, { everything }]) => everything) &&
    !sources.some(([, choice]) => isNothing(choice));
  const cores = sources
    .filter(([, choice]) => !isNothing(choice))
    .filter(([, { everything, except }]) => !every || !everything || except.length > 0)
    .map(([core, choice]) => ({ core, ...choice }));
  return { every, cores };
};

/** @returns whether there is something to save. */
export const copiesSomething = ({ every, cores }: Stored): boolean =>
  every || cores.length > 0;

/** @returns what a person must know of Cores that are linked later, or null. */
export const laterText = (
  { every, cores }: Stored,
  isEvery: boolean,
): string | null => {
  if (!isEvery || (!every && cores.length === 0)) return null;
  if (!every) return "Cores linked later are not part of this policy.";
  return cores.length > 0 ? "Cores linked later send everything." : null;
};

/** @returns the name of the target or the exception at a path, if it has one. */
const nameAt = (
  [list, position]: readonly string[],
  choice: Choice,
  tree: readonly Item[],
): string | undefined => {
  if (list !== "targets" && list !== "except") return undefined;
  const id = choice[list].at(Number(position));
  return id && findItem(tree, resource.idToString(id))?.name;
};

const withNames = (names: (string | undefined)[], reason: string): string =>
  [...names.filter((name) => name != null), reason].join(": ");

/**
 * @returns why a Core refused a choice. A reason about one line begins with the name of
 * that line, in place of its position.
 */
export const refusalText = (
  error: Error,
  choice: Choice,
  tree: readonly Item[],
): string =>
  PathError.matchExact(error)
    ? withNames([nameAt(error.path, choice, tree)], error.error.message)
    : error.message;

/**
 * @returns why a Core refused to store a policy. A reason about one Core that sends
 * begins with the name of that Core.
 */
export const storeRefusalText = (
  error: Error,
  { cores }: Stored,
  names: ByCore<string>,
  trees: ByCore<readonly Item[]>,
): string => {
  if (!PathError.matchExact(error)) return error.message;
  const [list, position, ...rest] = error.path;
  const source = list === "cores" ? cores.at(Number(position)) : undefined;
  if (source == null) return error.error.message;
  const { core } = source;
  return withNames(
    [names.get(core), nameAt(rest, source, trees.get(core) ?? [])],
    error.error.message,
  );
};
