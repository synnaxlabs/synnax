// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { APIRoute } from "astro";

import { requireStaff } from "@/access";
import { handle } from "@/respond";
import { setBanned } from "@/server/license/desktop";

/**
 * POST bans the user from Synnax Desktop without telling them: they cannot log in, and
 * their machines log out at their next renewal. Staff only.
 */
export const POST: APIRoute = async (context) =>
  await handle(async () => {
    const { portal } = context.locals;
    const session = await portal.session();
    requireStaff(session);
    await setBanned(portal.store, {
      userID: context.params.id ?? "",
      banned: true,
      actor: session.userID,
      now: portal.now(),
    });
    return new Response(null, { status: 204 });
  });
