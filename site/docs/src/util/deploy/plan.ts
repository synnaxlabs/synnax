// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unique } from "@synnaxlabs/x";

import { NEXT, resolve } from "@/util/version";

/** Requests the newest train. */
export const LATEST = "latest";
/** Requests the train before the newest one. */
export const PREVIOUS = "previous";

// These trains get no more patches, so their sites keep their last deploy. They shipped
// while `main` held their docs, so no ref of theirs builds them.
const FROZEN = new Set(["0.60", "0.61"]);

/** A deployment of one docs version. */
export interface Deployment {
  /** A train such as `0.61`, or `next`. */
  version: string;
  /** The Git ref the deployment builds. */
  ref: string;
  /** The host the deployment serves, such as `v0-60.docs.synnaxlabs.com`. */
  host: string;
}

export interface Options {
  /** Builds this ref instead. It needs exactly one version. */
  ref?: string;
  /**
   * A train whose docs a release changed. It deploys only if it has a site and is not
   * frozen.
   */
  changed?: string;
  /**
   * A release branch whose push changed its train's docs, such as `release/0.62`. The
   * train deploys as a changed train does, and only from the branch.
   */
  pushed?: string;
}

export interface Lookups {
  /** Lists the trains with a docs site, newest first. */
  trains: () => Promise<string[]>;
  /** Returns the newest stable Core release on a train, such as `0.60.1`. */
  newest: (train: string) => Promise<string>;
  /** Returns whether a ref exists and holds every commit of another ref. */
  holds: (ref: string, base: string) => Promise<boolean>;
}

export interface Plan {
  /** The deployments to run. */
  deployments: Deployment[];
  /**
   * The ref that builds each train with a site that is not frozen. When a new train
   * takes the root, the train it replaces moves to its own host, built from this ref.
   */
  refs: Record<string, string>;
}

/**
 * Plans the deployments of docs versions. `next` builds from `main`. A train builds
 * from its release branch if the branch holds the train's newest stable Core tag, else
 * from that tag, such as before the branch is cut. A frozen train builds only from a
 * given ref, and `latest`, `previous`, and a release skip it.
 * @param requested - Trains such as `0.62`, `next`, `latest`, or `previous`. `previous`
 * adds nothing while only one train exists.
 * @throws {Error} if no train has a site, if a version is neither `next` nor a train
 * with a site, if a frozen train comes without `ref`, if `ref` comes with more than one
 * version, or if a pushed branch lacks its train's newest stable Core tag, since the
 * train would then build from the tag without the pushed change.
 */
export const plan = async (
  requested: string[],
  { ref, changed, pushed }: Options,
  { trains: listTrains, newest, holds }: Lookups,
): Promise<Plan> => {
  const trains = await listTrains();
  if (trains.length === 0) throw new Error("No train has a docs site");
  const expand = (name: string): string[] => {
    if (name === LATEST) return trains.slice(0, 1).filter((t) => !FROZEN.has(t));
    if (name === PREVIOUS) return trains.slice(1, 2).filter((t) => !FROZEN.has(t));
    if (FROZEN.has(name) && ref == null)
      throw new Error(`Train ${name} is frozen, so it builds only from a given ref`);
    return [name];
  };
  const names = unique.unique(requested.flatMap(expand));
  const pushedTrain = pushed?.replace(/^release\//, "");
  for (const train of [changed, pushedTrain])
    if (
      train != null &&
      trains.includes(train) &&
      !FROZEN.has(train) &&
      !names.includes(train)
    )
      names.push(train);
  if (ref != null && names.length !== 1)
    throw new Error(`A ref builds exactly one version, not ${names.length}`);
  const refOf = async (train: string): Promise<[string, string]> => {
    const tag = `core/v${await newest(train)}`;
    const branch = `release/${train}`;
    return [train, (await holds(branch, tag)) ? branch : tag];
  };
  const refs = Object.fromEntries(
    await Promise.all(trains.filter((train) => !FROZEN.has(train)).map(refOf)),
  );
  if (
    pushedTrain != null &&
    names.includes(pushedTrain) &&
    refs[pushedTrain] !== pushed
  )
    throw new Error(
      `${pushed} lacks ${refs[pushedTrain]}, so a push to it cannot deploy ` +
        `${pushedTrain}. Merge the tag into the branch`,
    );
  const deployments = names.map((name) => {
    const { url } = resolve(name, trains, null);
    return {
      version: name,
      ref: ref ?? (name === NEXT ? "main" : refs[name]),
      host: new URL(url).host,
    };
  });
  return { deployments, refs };
};
