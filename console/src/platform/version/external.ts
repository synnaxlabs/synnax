// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Notifications } from "@/platform/notifications";
import { Notification } from "@/platform/version/Notification";

export * from "@/platform/version/Badge";
export {
  CORE_REFUSED_KEY_PREFIX,
  CORE_UPDATE_KEY_PREFIX,
  UPDATE_GUIDE_URL,
} from "@/platform/version/CoreNotice";
export * from "@/platform/version/format";
export { useNewerCore } from "@/platform/version/latestCore";
export * from "@/platform/version/Notification";
export * from "@/platform/version/Update";
export * from "@/platform/version/Updater";
export * from "@/platform/version/useInfoModal";

export const NOTIFICATIONS: Notifications.Notification[] = [Notification];
