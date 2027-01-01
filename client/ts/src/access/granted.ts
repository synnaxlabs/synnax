// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, map } from "@synnaxlabs/x";

import type { access } from "@/access/action";
import { allowRequest, scopeAllows } from "@/access/enforce";
import { policy } from "@/access/policy";
import type { auth } from "@/auth";
import { AccessDeniedError } from "@/errors";
import type { query } from "@/query";
import type { resource } from "@/resource";
import { user } from "@/user";

/** A permission question: may the subject apply the action to the objects? */
export interface GrantedQuery {
  objects: resource.ID | resource.ID[];
  action: access.Action;
}

/** The user a question asks about. Its role selects the policies that answer it. */
export interface Grantee extends Pick<user.User, "key" | "role"> {}

interface Verdict extends Grantee {
  policies: policy.Policy[];
  scope: auth.Scope | undefined;
  verdict: boolean;
}

export interface GrantedConfig {
  policies: policy.Client;
  /** Returns the subject the client logged in as, once logged in. */
  caller: () => resource.ID | undefined;
  /** Returns the scope that narrows the session of the client, if one does. */
  scope: () => auth.Scope | undefined;
}

type PolicyLive = ReturnType<policy.Client["watch"]>;

/**
 * The cached read surface for permission checks, answering {@link GrantedQuery}
 * questions against the cached policies of the grantee's role. Snapshot reads memoize
 * the verdict per query object, so render-hot callers pay a policy evaluation only when
 * the policies actually change. For the logged-in user, a scope that narrows the
 * session answers in place of the policies.
 */
export class Granted {
  private readonly policies: policy.Client;
  private readonly caller: () => resource.ID | undefined;
  private readonly scope: () => auth.Scope | undefined;
  private readonly ownQueries = new Map<string, policy.RetrieveMultipleParams>();
  private readonly queries = new Map<string, policy.RetrieveMultipleParams>();
  private readonly verdicts = new WeakMap<GrantedQuery, Verdict>();

  constructor(cfg: GrantedConfig) {
    this.policies = cfg.policies;
    this.caller = cfg.caller;
    this.scope = cfg.scope;
  }

  private isCaller(grantee: Grantee): boolean {
    const caller = this.caller();
    return caller?.type === user.TYPE_RESOURCE_ID.type && caller.key === grantee.key;
  }

  // Returns the caller's own policies, undefined before login, or null when the grantee
  // is the caller, who can always see the policies of its role.
  private ownPolicies(grantee: Grantee): PolicyLive | null | undefined {
    const caller = this.caller();
    if (caller == null) return undefined;
    if (this.isCaller(grantee)) return null;
    const q = map.getOrInsert(this.ownQueries, `${caller.type}:${caller.key}`, () => ({
      subjects: [caller],
    }));
    return this.policies.watch(q);
  }

  // A caller that can neither retrieve every policy nor holds the role sees only part
  // of the role's policies, so a verdict from them is not a real answer.
  private sees(role: Grantee["role"], own: policy.Policy[]): boolean {
    const subject = this.caller();
    return (
      subject != null &&
      (own.some((p) => p.role === role) ||
        allowRequest(
          { subject, objects: policy.TYPE_RESOURCE_ID, action: "retrieve" },
          own,
        ))
    );
  }

  // A stable query per role keeps repeat reads on the retriever's memo.
  private queryFor({ role }: Grantee): policy.RetrieveMultipleParams {
    return map.getOrInsert(this.queries, role, () => ({ roles: [role] }));
  }

  /**
   * Fetches the policies of the grantee's role and answers the question.
   *
   * @throws {AccessDeniedError} when the grantee is not the logged-in user and the
   * logged-in user cannot retrieve every policy of the grantee's role, because the Core
   * then leaves out the policies it cannot see.
   */
  async retrieve(grantee: Grantee, q: GrantedQuery): Promise<boolean> {
    return await this.watch(grantee, q).retrieve();
  }

  /**
   * Returns the live verdict. Its handlers fire only when the verdict flips: policy
   * churn that cannot change the answer never reaches them. Repeat cached reads with
   * the same query object skip the policy evaluation until the cached policies change.
   * For a grantee that is not the logged-in user, the cached verdict stays undefined
   * while the caller cannot see every policy of the grantee's role, and retrieve throws
   * {@link AccessDeniedError}.
   */
  watch(grantee: Grantee, q: GrantedQuery): query.Live<boolean> {
    const policies = this.policies.watch(this.queryFor(grantee));
    const verdictOf = (
      window: query.list.Window<policy.Policy, unknown> | undefined,
    ) => (window == null ? undefined : this.verdict(grantee, q, window.records));
    // The caller's own policies stay live, so the check follows a change of its role
    // or of its permission on policies.
    const hidden = (): boolean => {
      const own = this.ownPolicies(grantee);
      if (own === null) return false;
      const window = own?.getCached();
      return window == null || !this.sees(grantee.role, window.records);
    };
    return {
      retrieve: async (options) => {
        const { records } = await policies.retrieve(options);
        const own = this.ownPolicies(grantee);
        if (own !== null) {
          const ownRecords = own == null ? [] : (await own.retrieve(options)).records;
          if (!this.sees(grantee.role, ownRecords))
            throw new AccessDeniedError(
              "cannot answer for another user without permission to retrieve every " +
                "policy",
            );
        }
        return this.verdict(grantee, q, records);
      },
      getCached: () => (hidden() ? undefined : verdictOf(policies.getCached())),
      onChange: (handler) => {
        let prev = hidden() ? undefined : verdictOf(policies.getCached());
        const stops: destructor.Destructor[] = [];
        let followed: PolicyLive | undefined;
        // The caller is known only after login, so the watch of its policies starts
        // on the first change after it.
        const follow = () => {
          if (followed != null) return;
          const own = this.ownPolicies(grantee);
          if (own == null) return;
          followed = own;
          stops.push(own.onChange(() => emit()));
        };
        const emit = (window?: query.list.Window<policy.Policy, unknown>) => {
          follow();
          if (hidden()) return;
          const next = verdictOf(window ?? policies.getCached());
          if (next == null || next === prev) return;
          prev = next;
          handler(next);
        };
        follow();
        stops.push(policies.onChange(emit));
        return () => {
          for (const stop of stops) stop();
        };
      },
    };
  }

  private verdict(
    grantee: Grantee,
    q: GrantedQuery,
    policies: policy.Policy[],
  ): boolean {
    const scope = this.isCaller(grantee) ? this.scope() : undefined;
    const held = this.verdicts.get(q);
    if (
      held != null &&
      held.policies === policies &&
      held.scope === scope &&
      held.key === grantee.key &&
      held.role === grantee.role
    )
      return held.verdict;
    const { key, role } = grantee;
    const verdict =
      scope != null
        ? scopeAllows(scope, q)
        : allowRequest({ ...q, subject: user.resourceID(key) }, policies);
    this.verdicts.set(q, { key, role, policies, scope, verdict });
    return verdict;
  }
}
