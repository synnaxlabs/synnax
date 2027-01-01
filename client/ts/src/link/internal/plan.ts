// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, errors, semver } from "@synnaxlabs/x";

import { AccessDeniedError, LinkReleaseError, NotFoundError } from "@/errors";
import type { installation } from "@/installation";
import type { LinkedCaller, OwnCaller, UpdateCaller } from "@/link/internal/caller";
import { isCurrent } from "@/link/internal/driver";
import type { Key } from "@/link/types.gen";
import type { rack } from "@/rack";
import type { task } from "@/task";

/**
 * A Driver that its Core does not hold inside it, that does not have the release, and
 * that can update itself.
 */
export interface PlannedDriver {
  key: rack.Key;
  name: string;
  /** The tasks that run now. An update of the Driver stops them. */
  tasks: Pick<task.Payload, "key" | "name">[];
}

/**
 * Why a Core cannot update from here: one of the blocks that the Core itself names, or
 * - `unreachable`: no link to it is up.
 * - `denied`: the person is no administrator of it.
 * - `newer`: it has a newer release than the one to install.
 * - `refused`: it went back from this release before, and does not install it again
 *   until someone allows it on its computer.
 */
export type UpdateObstacle =
  | installation.UpdateState["updateBlocks"][number]
  | "unreachable"
  | "denied"
  | "newer"
  | "refused";

/** One Core of an update of linked Cores. */
export interface PlannedCore {
  /** Identifies the Core in the plan. It is the cluster key when that is known. */
  key: string;
  /** The links that lead to the Core, in order. Empty for the Core of the client. */
  path: Key[];
  name: string;
  /** The release of the Core at the last contact. */
  version?: string;
  /** What an update of the Core interrupts now. */
  activities: installation.UpdateState["state"]["activities"];
  /**
   * The Drivers that are on now and do not have the release. Null when the client
   * cannot read them, as over a link between two minor releases, or when the Core does
   * not run as a service.
   */
  drivers: PlannedDriver[] | null;
  /** Why the Core cannot update from here. Empty when it can. */
  obstacles: UpdateObstacle[];
  /**
   * Whether the client could not read the links of the Core, as over a link between two
   * minor releases. The plan then misses each Core that only those links lead to.
   */
  hasUnreadLinks: boolean;
}

const readTasks = async (
  client: UpdateCaller,
  key: rack.Key,
): Promise<PlannedDriver["tasks"]> => {
  const tasks = await client.tasks.retrieve({
    where: { rack: { eq: key }, internal: { eq: false } },
    includeStatus: true,
  });
  return tasks
    .filter(({ status }) => status?.details.running === true)
    .map(({ key, name }) => ({ key, name }));
};

/**
 * Finds the Drivers that are on, do not have the release, and can update themselves.
 * @param version - The release to have. Defaults to the one that the Core serves.
 */
const findOldDrivers = async (
  { racks }: Pick<UpdateCaller, "racks">,
  version?: string,
): Promise<Pick<PlannedDriver, "key" | "name">[]> => {
  const all = await racks.retrieve({ where: { embedded: { eq: false } } });
  const old = await Promise.all(
    all.map(async ({ key, name }) => {
      let state: rack.update.State;
      try {
        state = await racks.retrieveUpdate(key);
      } catch (error) {
        // Someone deleted the Driver after the list.
        if (NotFoundError.matches(error)) return null;
        throw errors.fromUnknown(error);
      }
      const { check, version: served } = state;
      const to = version ?? served;
      if (check?.updatable !== true || to == null) return null;
      return isCurrent(check.version, to) ? null : { key, name };
    }),
  );
  return old.filter((driver) => driver != null);
};

/** @returns whether a Driver of the Core can update to the release of the Core. */
export const hasOldDrivers = async (
  client: Pick<UpdateCaller, "racks">,
): Promise<boolean> => (await findOldDrivers(client)).length > 0;

const readDrivers = async (
  client: UpdateCaller,
  version: string,
): Promise<PlannedDriver[] | null> => {
  try {
    return await Promise.all(
      (await findOldDrivers(client, version)).map(async (driver) => ({
        ...driver,
        tasks: await readTasks(client, driver.key),
      })),
    );
  } catch (error) {
    if (LinkReleaseError.matches(error) || AccessDeniedError.matches(error))
      return null;
    throw errors.fromUnknown(error);
  }
};

/** What a link tells of a Core before the client reads the Core itself. */
interface KnownCore extends Pick<PlannedCore, "key" | "path" | "name" | "version"> {}

const createPlanned = (core: KnownCore): PlannedCore => ({
  ...core,
  activities: [],
  drivers: null,
  obstacles: [],
  hasUnreadLinks: true,
});

const readCore = async (
  client: UpdateCaller,
  version: string,
  core: KnownCore,
): Promise<PlannedCore> => {
  const base = createPlanned(core);
  try {
    const info = await client.installation.retrieveUpdate();
    if (info == null) return { ...base, obstacles: ["no_service"] };
    const { state, updateBlocks, refusedVersion } = info;
    const obstacles: UpdateObstacle[] = [...updateBlocks];
    if (semver.newer(state.version, version)) obstacles.push("newer");
    if (refusedVersion === version) obstacles.push("refused");
    return {
      ...base,
      version: state.version,
      activities: state.activities,
      drivers: await readDrivers(client, version),
      obstacles,
    };
  } catch (error) {
    return {
      ...base,
      obstacles: [AccessDeniedError.matches(error) ? "denied" : "unreachable"],
    };
  }
};

/** A Core whose links the plan still has to follow. */
interface Visit {
  /** Null when the client could not open the link to the Core. */
  client: UpdateCaller | null;
  core: PlannedCore;
}

/**
 * Finds the Cores that an update to a release has to reach: the Core of the client, and
 * each Core that its links lead to, over other Cores too. A Core that several paths
 * reach comes once, with the shortest path.
 *
 * A link between two minor releases passes no call through a second one, so a Core must
 * update before the Cores on its path. The plan has that order: the farthest Cores
 * first, and the Core of the client last.
 * @param version - The release to update to, such as `0.65.0`.
 * @throws {Unreachable} if the client cannot reach its own Core.
 */
export const planUpdate = async (
  client: OwnCaller,
  version: string,
): Promise<PlannedCore[]> => {
  const { details } = await client.connect();
  const own = await readCore(client, version, {
    key: details.clusterKey,
    path: [],
    name: details.coreName ?? "This Core",
    version: details.nodeVersion,
  });
  const found = new Map<string, PlannedCore>([[own.key, own]]);
  const opened: LinkedCaller[] = [];

  const follow = async ({ client, core }: Visit): Promise<Visit[]> => {
    if (client == null) return [];
    let links: Awaited<ReturnType<UpdateCaller["links"]["retrieve"]>>;
    try {
      links = await client.links.retrieve({ includeStatus: true });
    } catch (error) {
      if (core.path.length === 0) throw errors.fromUnknown(error);
      return [];
    }
    core.hasUnreadLinks = false;
    return await Promise.all(
      links.map(async ({ key, name, status }): Promise<Visit> => {
        const { cluster, version: last } = status?.details ?? {};
        const known: KnownCore = {
          key: cluster ?? key,
          path: [...core.path, key],
          name,
          version: last,
        };
        let linked: LinkedCaller;
        try {
          linked = await client.links.open(key);
        } catch {
          // The Core before it went away, or someone deleted the link.
          return {
            client: null,
            core: { ...createPlanned(known), obstacles: ["unreachable"] },
          };
        }
        opened.push(linked);
        return { client: linked, core: await readCore(linked, version, known) };
      }),
    );
  };

  const isUnreachable = ({ obstacles }: PlannedCore): boolean =>
    obstacles.includes("unreachable");

  try {
    let level: Visit[] = [{ client, core: own }];
    while (level.length > 0) {
      const next: Visit[] = [];
      for (const visit of (await Promise.all(level.map(follow))).flat()) {
        const known = found.get(visit.core.key);
        if (known != null && (!isUnreachable(known) || isUnreachable(visit.core)))
          continue;
        found.set(visit.core.key, visit.core);
        if (!isUnreachable(visit.core)) next.push(visit);
      }
      level = next;
    }
  } finally {
    // A linked client uses the login of the one before it, so the last closes first.
    for (const linked of opened.reverse()) await linked.close();
  }
  return sortUpdates([...found.values()]);
};

/**
 * @returns the Cores in the order in which they must update: the farthest first, and by
 * name, as the Core sorts its links, where several are equally far.
 */
export const sortUpdates = (cores: PlannedCore[]): PlannedCore[] =>
  cores.toSorted(
    (a, b) =>
      b.path.length - a.path.length ||
      compare.text(a.name, b.name) ||
      compare.text(a.key, b.key),
  );

/** How the releases on the path to a Core limit its update. */
export interface UpdateRoute {
  /**
   * The Cores on the path with another minor release now. The links between them pass
   * no update of a Driver, so the Drivers update after the last Core.
   */
  behind: PlannedCore[];
  /**
   * The Cores on the path that still have another minor release after the update. While
   * there is one, the Drivers keep their release.
   */
  left: PlannedCore[];
  /**
   * The Cores that still need the release before the client can reach the Core again.
   * Empty when it can reach the Core after the update.
   */
  cutOffBy: PlannedCore[];
}

const isSameMinor = (a: string | undefined, b: string | undefined): boolean =>
  a != null && b != null && semver.equal(a, b, { patchIgnored: true });

/**
 * Finds how the releases on the path to a Core limit its update.
 * @param core - A Core of the plan.
 * @param cores - The whole plan, from {@link planUpdate}.
 * @param updated - The keys of the Cores that are to update.
 * @param version - The release to update to.
 */
export const planRoute = (
  core: PlannedCore,
  cores: PlannedCore[],
  updated: string[],
  version: string,
): UpdateRoute => {
  const before = core.path.flatMap((_, i) => {
    const path = core.path.slice(0, i).join();
    return cores.filter((c) => c.path.join() === path);
  });
  const versionAfter = (c: PlannedCore): string | undefined =>
    updated.includes(c.key) ? version : c.version;
  const isBack = (c: PlannedCore): boolean => !isSameMinor(versionAfter(c), version);
  const line = [...before, core].filter((c) => c.version != null);
  // No call passes two links that each join two minor releases.
  const breaks = line.filter(
    (c, i) => i > 0 && !isSameMinor(versionAfter(line[i - 1]), versionAfter(c)),
  );
  return {
    behind: before.filter((c) => !isSameMinor(c.version, version)),
    left: before.filter(isBack),
    cutOffBy: breaks.length > 1 ? line.filter(isBack) : [],
  };
};
