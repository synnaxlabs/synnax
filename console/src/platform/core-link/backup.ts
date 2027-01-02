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
  core,
  DisconnectedError,
  link,
  NotFoundError,
  type Synnax,
  user,
} from "@synnaxlabs/client";

import { allOrNothing } from "@/platform/core-link/undo";

/** Each role that a link gives, with the one that also lets its user make backups. */
const WITH_BACKUPS: Record<string, string> = {
  Viewer: "Viewer with backups",
  Engineer: "Managing Core with backups",
};

/** Whether this Core may make backups of a linked one. */
export interface Right {
  /** The user of this Core on the other one. */
  user: user.User;
  isGranted: boolean;
  /** The role that adds only this right to its own, or undefined when none does. */
  role?: string;
}

/**
 * Reads from a linked Core whether the user of the link may make backups there.
 * @param linked - A client that `links.open` made. Its own answer on what is granted is
 * about the person here, so this reads the policies of the user.
 */
export const retrieveRight = async (linked: Synnax): Promise<Right> => {
  const holder = await linked.users.current.retrieve();
  const [policies, roles] = await Promise.all([
    linked.access.policies.retrieve({ roles: [holder.role] }),
    linked.access.roles.retrieve({}),
  ]);
  const isGranted = access.allowRequest(
    {
      subject: user.resourceID(holder.key),
      objects: core.BACKUP_RESOURCE_ID,
      action: "create",
    },
    policies,
  );
  const name = roles.find(({ key }) => key === holder.role)?.name;
  return {
    user: holder,
    isGranted,
    role: name == null ? undefined : WITH_BACKUPS[name],
  };
};

export interface KeepBackupsParams {
  /** The client of this Core, or null while the Console has none. */
  here: Synnax | null;
  /** The key of the link to the Core to back up. */
  key: link.Key;
  /** How this Core keeps the backups, or null for no more. */
  backups: link.Backups | null;
}

/**
 * Sets how this Core keeps backups of a linked one. The backups that it has stay when it
 * is to keep no more.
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
  right: Right;
}

/**
 * Gives the user of a link the right to make backups on the other Core, and sets how
 * this Core keeps them. The user gets its old role back when that fails.
 * @throws {AccessDeniedError} if the person may not give roles on the other Core.
 * @throws {NotFoundError} if the other Core has no role that fits.
 */
export const allowBackups = async ({
  there,
  right: { user: holder, role: name },
  ...keep
}: AllowBackupsParams): Promise<void> => {
  const roles =
    name == null
      ? []
      : await there.access.roles.retrieve({ where: { name: { eq: name } } });
  // Only a role that the Core ships has the rights that its name promises.
  const fits = roles.find(({ internal }) => internal);
  if (fits == null) throw new NotFoundError(`role ${name ?? "with backups"} not found`);
  await allOrNothing(async (undo) => {
    await there.users.setRole(holder.key, fits.key);
    undo.add(`the role ${fits.name} of the user ${holder.name}`, async () => {
      await there.users.setRole(holder.key, holder.role);
    });
    await keepBackups(keep);
  });
};
