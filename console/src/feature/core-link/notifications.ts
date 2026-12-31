// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type status } from "@synnaxlabs/client";
import * as z from "zod";

import { Task } from "@/feature/core-link/task";
import type { Notifications } from "@/platform/notifications";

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

const RANGES_RULE: Notifications.Rule = {
  ...COPY_RULE,
  // The key of the progress names the cluster of the other Core.
  statesInPlace: async (params) => {
    const cluster = params.key.slice(Task.RANGES_PROGRESS_KEY_PREFIX.length);
    const links = await params.client.links.retrieve({ includeStatus: true });
    const there = links.find(({ status }) => status?.details.cluster === cluster);
    return there != null && (await isOutageShown(params, there.key));
  },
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

/** The notification rules of the progress of a copy, which no thing owns. */
export const NOTIFICATION_KEY_RULES: Notifications.KeyRules = {
  [Task.PROGRESS_KEY_PREFIX]: COPY_RULE,
  [Task.RANGES_PROGRESS_KEY_PREFIX]: RANGES_RULE,
};

const LINK_TASK_TYPES: string[] = [link.backup.TASK_TYPE, link.copy.TASK_TYPE];
const linkConfigZ = z.object({ link: link.keyZ });

/**
 * Adds to the rule of tasks that a place that shows why a link is down also shows the
 * problem which that gives a task of the link: a copy or a backup.
 */
export const withLinkInPlace = (rule: Notifications.Rule): Notifications.Rule => ({
  ...rule,
  statesInPlace: async (params) => {
    if (await rule.statesInPlace?.(params)) return true;
    const { type, config } = await params.client.tasks.retrieve({ key: params.key });
    if (!LINK_TASK_TYPES.includes(type)) return false;
    return await isOutageShown(params, linkConfigZ.parse(config).link);
  },
});
