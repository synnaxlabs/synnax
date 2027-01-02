// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  AccessDeniedError,
  core,
  DisconnectedError,
  link,
  NotFoundError,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import { allOrNothing } from "@/platform/core-link/undo";

/** Starts the key of the status of the backups of each linked Core. */
export const BACKUP_KEY_PREFIX = "link_backup:";

/** Each role that a link gives, with the one that also lets its user make backups. */
const WITH_BACKUPS: Record<string, string> = {
  Viewer: "Viewer with backups",
  Engineer: "Managing Core with backups",
};

/**
 * Finds the other links that also keep backups of the Core that a link leads to. Two
 * links can lead to one Core, whose backups they then share. A link that never
 * connected is one of them, since it can lead there too.
 */
export const findSharers = (
  links: link.Link[],
  { key, status }: link.Link,
): link.Link[] => {
  const cluster = status?.details.cluster;
  return links.filter((other) => {
    if (other.key === key || other.backups == null) return false;
    const leadsTo = other.status?.details.cluster;
    return leadsTo == null || leadsTo === cluster;
  });
};

const isKnown = ({ status }: link.Link): boolean => status?.details.cluster != null;

const keepOf = ({ backups }: link.Link): number => backups?.keep ?? 0;

/** Finds the link whose number holds, of those known to lead to one Core. */
export const findKeeper = (sharers: link.Link[]): link.Link | undefined =>
  sharers.filter(isKnown).sort((a, b) => keepOf(b) - keepOf(a))[0];

/**
 * Counts the backups that this Core deletes when the given links keep them. The known
 * link with the lowest key deletes, and the largest number holds. Nothing goes while a
 * link that never connected has a key that is lower still.
 */
export const countSurplus = (stored: number, sharers: link.Link[]): number => {
  const [lowest] = sharers
    .filter(isKnown)
    .map(({ key }) => key)
    .sort();
  if (lowest == null) return 0;
  if (sharers.some((l) => !isKnown(l) && l.key < lowest)) return 0;
  return Math.max(0, stored - Math.max(...sharers.map(keepOf)));
};

export interface DescribeRestParams {
  hereName: string;
  /** The name of the other Core. */
  name: string;
  /** How many backups of it this Core has. */
  stored: number;
  sharers: link.Link[];
}

/** Says what happens to the backups of a Core when one link keeps no more of them. */
export const describeRest = ({
  hereName,
  name,
  stored,
  sharers,
}: DescribeRestParams): string => {
  const keeper = findKeeper(sharers);
  if (keeper == null) return `${hereName} makes no more backups of ${name}.`;
  const surplus = countSurplus(stored, sharers);
  const deleted =
    surplus === 0
      ? ""
      : ` It deletes the ${surplus === 1 ? "oldest one" : `${surplus} oldest ones`}.`;
  return `${hereName} still keeps backups of ${name} over the link ${keeper.name}.${deleted}`;
};

/** Whether this Core may make backups of a linked one. */
export interface Right {
  /** The user of this Core on the other one. */
  user: user.User;
  /** The name of the role of that user. */
  role?: string;
  isGranted: boolean;
  /** The role that adds only this right to its own, or undefined when none does. */
  larger?: string;
}

const retrieveRightOf = async (there: Synnax, holder: user.User): Promise<Right> => {
  const [policies, roles] = await Promise.all([
    there.access.policies.retrieve({ roles: [holder.role] }),
    there.access.roles.retrieve({}),
  ]);
  const isGranted = access.allowRequest(
    {
      subject: user.resourceID(holder.key),
      objects: core.BACKUP_RESOURCE_ID,
      action: "create",
    },
    policies,
  );
  const role = roles.find(({ key }) => key === holder.role);
  return {
    user: holder,
    role: role?.name,
    isGranted,
    // Only a role that the Core ships has the rights that its name promises.
    larger: role?.internal === true ? WITH_BACKUPS[role.name] : undefined,
  };
};

/**
 * Reads from a linked Core whether the user of the link may make backups there.
 * @param linked - A client that `links.open` made. Its own answer on what is granted is
 * about the person here, so this reads the policies of the user.
 */
export const retrieveRight = async (linked: Synnax): Promise<Right> =>
  await retrieveRightOf(linked, await linked.users.current.retrieve());

export interface KeepBackupsParams {
  /** The client of this Core, or null while the Console has none. */
  here: Synnax | null;
  /** The key of the link to the Core to back up. */
  key: link.Key;
  /** How this Core keeps the backups, or null for no more. */
  backups: link.Backups | null;
}

/**
 * Sets how this Core keeps backups of a linked one. The backups that it has stay when
 * it is to keep no more.
 */
export const keepBackups = async ({
  here,
  key,
  backups,
}: KeepBackupsParams): Promise<void> => {
  if (here == null) throw new DisconnectedError();
  await here.links.dispatch(key, link.set({ path: ["backups"], value: backups }));
};

export interface AllowBackupsParams extends KeepBackupsParams {
  /** The other Core, with the login of a person who may give roles there. */
  there: Synnax;
  /** The name of the other Core here. */
  name: string;
  /** The cluster of the other Core, as the link knows it. */
  cluster?: string;
  /** The key of the user of this Core there. */
  holder: user.Key;
}

/**
 * Gives the user of a link the right to make backups on the other Core, and sets how
 * this Core keeps them. The user gets its old role back when that fails.
 * @throws {Error} with a message for the person if the login leads to another Core or
 * may not give roles.
 * @throws {NotFoundError} if the other Core has no role that fits.
 */
export const allowBackups = async ({
  there,
  name,
  cluster,
  holder: holderKey,
  ...keep
}: AllowBackupsParams): Promise<void> => {
  const { details } = await there.connect();
  if (cluster != null && details.clusterKey !== cluster)
    throw new Error(`Another Core answers this Console at the address of ${name}.`);
  // The role can have changed since the dialog opened.
  const holder = await there.users.retrieve({ key: holderKey });
  const { role, isGranted, larger } = await retrieveRightOf(there, holder);
  if (isGranted) {
    await keepBackups(keep);
    return;
  }
  const roles =
    larger == null
      ? []
      : await there.access.roles.retrieve({ where: { name: { eq: larger } } });
  const fits = roles.find(({ internal }) => internal);
  if (fits == null)
    throw new NotFoundError(`role ${larger ?? "with backups"} not found`);
  await allOrNothing(
    async (undo) => {
      const giveBack = (): void =>
        undo.add(`the role of the user ${holder.name}`, async () => {
          await there.users.setRole(holder.key, holder.role);
        });
      try {
        await there.users.setRole(holder.key, fits.key);
      } catch (e) {
        if (AccessDeniedError.matches(e))
          throw new Error(
            `This login may not give roles on ${name}. Log in as an Owner of ${name}.`,
            { cause: e },
          );
        // The answer can be lost after the other Core gave the role.
        giveBack();
        throw errors.fromUnknown(e);
      }
      giveBack();
      await keepBackups(keep);
    },
    () =>
      `The user ${holder.name} can still have the role ${fits.name}. Ask an Owner of ${name} to give it the role ${role} again.`,
  );
};
