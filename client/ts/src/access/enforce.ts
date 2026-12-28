// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array } from "@synnaxlabs/x";

import type { access } from "@/access/action";
import { policy } from "@/access/policy";
import type { auth } from "@/auth";
import type { resource } from "@/resource";

/**
 * Request represents an access control request to check if a subject
 * can perform an action on one or more objects.
 */
export interface Request {
  /** The subject making the request (typically a user) */
  subject: resource.ID;
  /** The action being requested */
  action: access.Action;
  /** The objects being accessed */
  objects: resource.ID | resource.ID[];
}

const sameID = (a: resource.ID, b: resource.ID): boolean =>
  a.type === b.type && a.key === b.key;

const retrievesOwn = (
  subject: resource.ID,
  obj: resource.ID,
  policies: policy.Policy[],
): boolean =>
  sameID(obj, subject) ||
  policies.some(({ key }) => sameID(obj, policy.resourceID(key)));

const allows = (p: policy.Policy, action: access.Action, obj: resource.ID): boolean =>
  p.actions.includes(action) &&
  p.objects.some((o) => o.type === obj.type && (o.key === "" || o.key === obj.key));

/**
 * Checks if a request is allowed based on the provided policies, as the Core does.
 *
 * @remarks
 * A request is allowed only when a policy allows the action on each requested object. A
 * policy allows it when its actions include the requested action, and one of its
 * objects has the type of the requested object and either an empty key or the same key.
 * A subject can always retrieve its own record and the policies of its role.
 */
export const allowRequest = (req: Request, policies: policy.Policy[]): boolean => {
  const { action } = req;
  return array
    .toArray(req.objects)
    .every(
      (obj) =>
        (action === "retrieve" && retrievesOwn(req.subject, obj, policies)) ||
        policies.some((p) => allows(p, action, obj)),
    );
};

// The types of the records that decide what a subject may do.
const GRANT_TYPES: resource.Type[] = ["user", "role", "policy"];

/**
 * Checks if a scope allows a request of the session that it narrows, as the Core does.
 *
 * @remarks
 * A permission covers every record of its types. A narrowed session never changes a
 * user, a role, or a policy. The Core also refuses what the role of the session's
 * subject does not allow, which the scope does not show.
 */
export const scopeAllows = (
  { permissions }: auth.Scope,
  { action, objects }: Omit<Request, "subject">,
): boolean =>
  array
    .toArray(objects)
    .every(
      ({ type }) =>
        (action === "retrieve" || !GRANT_TYPES.includes(type)) &&
        permissions.some((p) => p.types.includes(type) && p.actions.includes(action)),
    );
