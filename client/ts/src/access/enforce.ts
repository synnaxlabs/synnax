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

/**
 * Checks if a request is allowed based on the provided policies, as the Core does.
 *
 * @param req - The access request to check
 * @param policies - The policies of the subject's role
 * @returns true if the request is allowed, false otherwise
 *
 * @remarks
 * A request is allowed only when a policy allows the action on each requested object. A
 * policy allows it when its actions include the requested action, and one of its
 * objects has the type of the requested object and either an empty key or the same key.
 * A subject can always retrieve its own record and the policies of its role.
 */
export const allowRequest = (req: Request, policies: policy.Policy[]): boolean => {
  const objs = array.toArray(req.objects);
  const { action } = req;
  for (const requestedObj of objs) {
    if (action === "retrieve" && retrievesOwn(req.subject, requestedObj, policies))
      continue;
    let allowed = false;

    for (const policy of policies) {
      const actionAllowed = policy.actions.includes(action);
      if (!actionAllowed) continue;

      // Type-level match: empty key means the policy applies to all instances of this
      // type.
      for (const policyObj of policy.objects)
        if (policyObj.key === "") {
          if (policyObj.type === requestedObj.type) {
            allowed = true;
            break;
          }
        } else if (
          policyObj.type === requestedObj.type &&
          policyObj.key === requestedObj.key
        ) {
          allowed = true;
          break;
        }

      if (allowed) break;
    }

    if (!allowed) return false;
  }

  return true;
};
