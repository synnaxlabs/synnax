// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";

import type { Item, Shared } from "@/feature/cluster/replication/tree";

/**
 * What a policy copies from one Core: all of it or only its targets, without the
 * exceptions. The nearest entry above a channel decides, so with all of it a target is
 * what an exception above it must not take away.
 */
export interface Choice {
  everything: boolean;
  targets: resource.ID[];
  except: resource.ID[];
}

export const NOTHING: Choice = { everything: false, targets: [], except: [] };

/** @returns what the choice says at an item itself, if it says anything. */
const createReader = ({
  targets,
  except,
}: Choice): ((item: Item) => boolean | undefined) => {
  const taken = new Set(targets.map((id) => resource.idToString(id)));
  const left = new Set(except.map((id) => resource.idToString(id)));
  return ({ key }) => {
    if (taken.has(key)) return true;
    return left.has(key) ? false : undefined;
  };
};

/** @returns the keys of the channels in the tree that the choice copies. */
export const chosenIn = (tree: readonly Item[], choice: Choice): Set<string> => {
  const read = createReader(choice);
  const chosen = new Set<string>();
  const visit = (item: Item, above: boolean): void => {
    const { id, items } = item;
    const isIn = read(item) ?? above;
    if (id.type === "channel" && isIn) chosen.add(id.key);
    items.forEach((inner) => visit(inner, isIn));
  };
  tree.forEach((item) => visit(item, choice.everything));
  return chosen;
};

/**
 * Ticks or unticks a line, and names exactly that line: a folder takes its later
 * channels along, a channel does not. What nobody touched stays as it was, also what
 * the tree does not hold.
 * @param ids - What the lines are on this Core.
 */
export const tick = (
  tree: readonly Item[],
  choice: Choice,
  ids: readonly resource.ID[],
  on: boolean,
): Choice => {
  const picked = new Set(ids.map((id) => resource.idToString(id)));
  const read = createReader(choice);
  const unseen = new Set(
    [...choice.targets, ...choice.except].map((id) => resource.idToString(id)),
  );
  const targets: resource.ID[] = [];
  const except: resource.ID[] = [];
  const see = ({ key, items }: Item): void => {
    unseen.delete(key);
    if (unseen.size > 0) items.forEach(see);
  };
  /** @returns how many channels are chosen in the item, and whether a line in it is. */
  const visit = (item: Item, above: boolean): { chosen: number; isPicked: boolean } => {
    const { key, id, items } = item;
    if (picked.has(key)) {
      see(item);
      if (on !== above) (on ? targets : except).push(id);
      return { chosen: on ? Math.max(1, countIn(item)) : 0, isPicked: true };
    }
    unseen.delete(key);
    const own = read(item);
    const isIn = own ?? above;
    const [firstTarget, firstExcept] = [targets.length, except.length];
    if (own != null) (own ? targets : except).push(id);
    let chosen = id.type === "channel" && isIn ? 1 : 0;
    let isPicked = false;
    items.forEach((inner) => {
      const found = visit(inner, isIn);
      chosen += found.chosen;
      isPicked ||= found.isPicked;
    });
    // Nothing is left of it, so its later channels must not follow either.
    if (own === true && isPicked && chosen === 0) {
      targets.length = firstTarget;
      except.length = firstExcept;
      if (above) except.push(id);
    }
    return { chosen, isPicked };
  };
  const { everything } = choice;
  let left = 0;
  tree.forEach((item) => (left += visit(item, everything).chosen));
  const isUnseen = (id: resource.ID): boolean => unseen.has(resource.idToString(id));
  if (everything && left === 0) return NOTHING;
  return {
    everything,
    targets: [...choice.targets.filter(isUnseen), ...targets],
    except: [...choice.except.filter(isUnseen), ...except],
  };
};

const countIn = ({ id, items }: Item): number =>
  items.reduce((sum, item) => sum + countIn(item), id.type === "channel" ? 1 : 0);

/**
 * Makes everything of the choices of a person who ticked each folder at the top of each
 * Core, so that later folders follow too. What is left out inside stays left out.
 * @param trees - What each Core holds, by its key. A choice without a tree stays.
 */
export const widen = (
  trees: ReadonlyMap<string, readonly Item[]>,
  choices: ReadonlyMap<string, Choice>,
): ReadonlyMap<string, Choice> => {
  let hasFolder = false;
  for (const [core, tree] of trees) {
    const choice = choices.get(core) ?? NOTHING;
    if (choice.everything) continue;
    const read = createReader(choice);
    for (const item of tree) {
      // Nobody sees a folder without channels, so nobody can tick it.
      if (countIn(item) === 0) continue;
      if (read(item) !== true) return choices;
      hasFolder ||= item.id.type !== "channel";
    }
  }
  if (!hasFolder) return choices;
  const wide = new Map(choices);
  trees.forEach((tree, core) => {
    const { targets, except } = choices.get(core) ?? NOTHING;
    const top = new Set(tree.map(({ key }) => key));
    wide.set(core, {
      everything: true,
      targets: targets.filter((id) => !top.has(resource.idToString(id))),
      except,
    });
  });
  return wide;
};

/** What the chooser shows of the choices of several Cores. */
export interface Marks {
  /** The keys of the channels that each Core with them copies. */
  ticked: ReadonlySet<string>;
  /**
   * The keys of the lines that are neither on nor off: the Cores differ, or the
   * channels of a folder are on and the folder itself is not.
   */
  partial: ReadonlySet<string>;
}

/** @returns the marks of the lines, for the choice of each Core by its key. */
export const marksOf = (
  lines: readonly Shared[],
  choices: ReadonlyMap<string, Choice>,
): Marks => {
  const ticked = new Set<string>();
  const partial = new Set<string>();
  const cores = new Map(
    [...choices].map(([core, choice]) => [
      core,
      { read: createReader(choice), everything: choice.everything },
    ]),
  );
  /** @returns whether each channel in the line is ticked. */
  const visit = (
    { key, type, on, items }: Shared,
    above: ReadonlyMap<string, boolean>,
  ): boolean => {
    const now = new Map<string, boolean>();
    on.forEach((item, core) => {
      const reader = cores.get(core);
      if (reader == null) return;
      now.set(core, reader.read(item) ?? above.get(core) ?? reader.everything);
    });
    const states = [...now.values()];
    const isOn = states.length > 0 && states.every((state) => state);
    if (type === "channel") {
      if (isOn) ticked.add(key);
      else if (states.includes(true)) partial.add(key);
      return isOn;
    }
    let isFull = items.length > 0;
    items.forEach((item) => {
      if (!visit(item, now)) isFull = false;
    });
    if (isFull && !isOn) partial.add(key);
    return isFull;
  };
  lines.forEach((line) => visit(line, new Map()));
  return { ticked, partial };
};
