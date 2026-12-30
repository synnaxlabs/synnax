// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Task } from "@/feature/core-link/task";
import type { Notifications } from "@/platform/notifications";

/**
 * The notification rule of a link to another Core and of a copy to it. Both notify only
 * on a problem, and on a warning only if it lasts 5 s.
 */
export const NOTIFICATION_RULE: Notifications.Rule = {
  kind: () => "state",
  warningsDelayed: true,
};

/** The notification rules of the progress of a copy, which no thing owns. */
export const NOTIFICATION_KEY_RULES: Notifications.KeyRules = {
  [Task.PROGRESS_KEY_PREFIX]: NOTIFICATION_RULE,
  [Task.RANGES_PROGRESS_KEY_PREFIX]: NOTIFICATION_RULE,
};
