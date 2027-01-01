// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type status } from "@synnaxlabs/client";
import * as z from "zod";

import type { Notifications } from "@/platform/notifications";

/** Starts the key of the status of the copies over each link. */
export const REPLICATION_KEY_PREFIX = "replication:";

// A link that is up is no cause, and only a person can repair one with an error.
const OTHER_CAUSES: (status.Variant | undefined)[] = [undefined, "success", "error"];

/** Resolves whether a place shows why the link is down, and it can come back itself. */
const isOutageShown = async (
  { client, isShown }: Notifications.PlaceParams,
  key: link.Key,
): Promise<boolean> => {
  if (!(await isShown(link.resourceID(key)))) return false;
  const { status } = await client.links.retrieve({ key, includeStatus: true });
  return !OTHER_CAUSES.includes(status?.variant);
};

/** A copy notifies only on a problem, and on a warning only if it lasts 5 s. */
const COPY_RULE: Notifications.Rule = { kind: () => "state", warningsDelayed: true };

const REPLICATION_RULE: Notifications.Rule = {
  ...COPY_RULE,
  statesInPlace: async (params) =>
    await isOutageShown(params, params.key.slice(REPLICATION_KEY_PREFIX.length)),
};

/**
 * The notification rule of a link to another Core. It notifies as a copy does, but one
 * outage notifies once, however often its reason changes.
 */
export const NOTIFICATION_RULE: Notifications.Rule = {
  ...COPY_RULE,
  statesInPlace: async (params) => await isOutageShown(params, params.key),
  descriptionsSilent: true,
};

/** The notification rules of the copies over a link, which no thing owns. */
export const NOTIFICATION_KEY_RULES: Notifications.KeyRules = {
  [REPLICATION_KEY_PREFIX]: REPLICATION_RULE,
};

const linkConfigZ = z.object({ link: link.keyZ });

/**
 * Adds to the rule of tasks that a place that shows why a link is down also shows the
 * problem which that gives a backup over the link.
 */
export const withLinkInPlace = (rule: Notifications.Rule): Notifications.Rule => ({
  ...rule,
  statesInPlace: async (params) => {
    if (await rule.statesInPlace?.(params)) return true;
    const { type, config } = await params.client.tasks.retrieve({ key: params.key });
    if (type !== link.backup.TASK_TYPE) return false;
    return await isOutageShown(params, linkConfigZ.parse(config).link);
  },
});
