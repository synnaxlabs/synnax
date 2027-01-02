// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Notifications } from "@/platform/notifications";

/** Starts the key of the status of the copies over each link. */
const REPLICATION_KEY_PREFIX = "replication:";

/** Starts the key of the status of the policies that go over each link. */
const POLICIES_KEY_PREFIX = "replication_policies:";

/** Starts the key of the status of the backups of each linked Core. */
const BACKUP_KEY_PREFIX = "link_backup:";

/** They notify only on a problem, and on a warning only if it lasts 5 s. */
const COPY_RULE: Notifications.Rule = {
  kind: () => "state",
  warningsDelayed: true,
};

/**
 * The notification rule of a link to another Core. It notifies as a copy does, but one
 * outage notifies once, however often its reason changes.
 */
export const NOTIFICATION_RULE: Notifications.Rule = {
  ...COPY_RULE,
  descriptionsSilent: true,
};

/** The rules of copies, policies, and backups over a link, which no thing owns. */
export const NOTIFICATION_KEY_RULES: Notifications.KeyRules = {
  [REPLICATION_KEY_PREFIX]: COPY_RULE,
  [POLICIES_KEY_PREFIX]: COPY_RULE,
  [BACKUP_KEY_PREFIX]: COPY_RULE,
};
