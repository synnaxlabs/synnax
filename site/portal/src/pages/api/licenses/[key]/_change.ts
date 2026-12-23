// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { APIRoute } from "astro";

import { licenseFor, requireStaff } from "@/access";
import { handle } from "@/respond";
import type { schema, Store } from "@/server/db";
import { HTTPError } from "@/server/errors";
import type { RevokeArgs } from "@/server/license/issue";
import type { Notice } from "@/server/mail";
import { emails } from "@/server/session";

export interface Change {
  /** Saves the change and returns the changed license. */
  apply: (store: Store, args: RevokeArgs) => Promise<schema.License>;
  notice: (lic: schema.License, org: schema.Organization) => Notice;
  /** The change in the past tense, as in "revoked". */
  done: string;
}

/**
 * @returns a POST route that applies change to a license and mails the organization.
 * Staff only. When the mail fails it answers 502 and says the change is saved, so staff
 * do not apply it again.
 */
export const createChangeRoute =
  ({ apply, notice, done }: Change): APIRoute =>
  async (context) =>
    await handle(async () => {
      const key = context.params.key ?? "";
      const { portal } = context.locals;
      const session = await portal.session();
      requireStaff(session);
      const { organization } = await licenseFor(portal, session, key);
      // A failed lookup must fail before the change is saved, so a retry is safe.
      const to = await emails(portal.directory, organization);
      const license = await apply(portal.store, {
        licenseKey: key,
        actor: session.userID,
        now: portal.now(),
      });
      if (to.length > 0)
        try {
          await portal.mail.send({ to, ...notice(license, organization) });
        } catch (err) {
          throw new HTTPError(
            502,
            `"${license.label}" is ${done}, but the email about it failed.`,
            "mail_failed",
            { cause: err },
          );
        }
      return new Response(null, { status: 204 });
    });
