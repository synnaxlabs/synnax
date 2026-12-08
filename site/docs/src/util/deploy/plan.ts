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
   * A train whose docs a release or a push to its branch changed. It deploys only if it
   * has a site and is not frozen.
   */
  changed?: string;
  /** Deploys a ref even when it lacks the commit that its host serves now. */
  force?: boolean;
}

/** The deployment that a host serves now. */
export interface Live {
  /** The docs version it describes, such as `0.62` or `next`. */
  version: string;
  /** The commit it builds. */
  commit: string;
}

export interface Lookups {
  /** Lists the trains with a docs site, newest first. */
  trains: () => Promise<string[]>;
  /** Returns the newest stable Core release on a train, such as `0.60.1`. */
  newest: (train: string) => Promise<string>;
  /** Returns whether a ref exists and holds every commit of another ref. */
  holds: (ref: string, base: string) => Promise<boolean>;
  /**
   * Returns the deployment that a host serves now, or null if the host serves none or
   * its deployment records no version or commit.
   */
  live: (host: string) => Promise<Live | null>;
}

/**
 * Plans the deployments of docs versions. `next` builds from `main`. A train builds
 * from its newest stable Core tag, or from its release branch if the branch holds that
 * tag. A patch released from `main` leaves the branch behind its newest tag. A frozen
 * train builds only from a given ref, and `latest`, `previous`, and a release skip it.
 * A ref that lacks the commit its host serves for the same version would remove live
 * pages, so the plan refuses it unless `force` is set.
 * @param requested - Trains such as `0.62`, `next`, `latest`, or `previous`. `previous`
 * adds nothing while only one train exists.
 * @throws {Error} if no train has a site, if a version is neither `next` nor a train
 * with a site, if a frozen train comes without `ref`, if `ref` comes with more than one
 * version, or if a ref lacks the commit that its host serves for the same version.
 */
export const plan = async (
  requested: string[],
  { ref, changed, force = false }: Options,
  { trains: listTrains, newest, holds, live }: Lookups,
): Promise<Deployment[]> => {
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
  if (
    changed != null &&
    trains.includes(changed) &&
    !FROZEN.has(changed) &&
    !names.includes(changed)
  )
    names.push(changed);
  if (ref != null && names.length !== 1)
    throw new Error(`A ref builds exactly one version, not ${names.length}`);
  const refOf = async (name: string): Promise<string> => {
    if (name === NEXT) return "main";
    const tag = `core/v${await newest(name)}`;
    const branch = `release/${name}`;
    return (await holds(branch, tag)) ? branch : tag;
  };
  const deployments = await Promise.all(
    names.map(async (name) => {
      const { url } = resolve(name, trains, null);
      return {
        version: name,
        ref: ref ?? (await refOf(name)),
        host: new URL(url).host,
      };
    }),
  );
  if (force) return deployments;
  const lacking = await Promise.all(
    deployments.map(async ({ version, ref: built, host }) => {
      const served = await live(host);
      if (served == null || served.version !== version) return null;
      if (await holds(built, served.commit)) return null;
      return `${version} at ${built} lacks ${served.commit}, which ${host} serves now`;
    }),
  );
  const reasons = lacking.filter((reason) => reason != null);
  if (reasons.length > 0)
    throw new Error(
      `${reasons.join("; ")}. Deploy a ref that holds it, or set force to replace it.`,
    );
  return deployments;
};
