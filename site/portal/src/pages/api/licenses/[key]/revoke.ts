// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createChangeRoute } from "@/pages/api/licenses/[key]/_change";
import { revoke } from "@/server/license/issue";
import { revoked } from "@/server/license/notice";

/** POST revokes a license and mails the organization. Staff only. */
export const POST = createChangeRoute({
  apply: revoke,
  notice: revoked,
  done: "revoked",
});
