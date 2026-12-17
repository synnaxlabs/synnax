// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { map } from "@synnaxlabs/x";

import type { access } from "@/access/action";
import { allowRequest } from "@/access/enforce";
import { policy } from "@/access/policy";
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
  verdict: boolean;
}

export interface GrantedConfig {
  policies: policy.Client;
  /** Returns the subject the client logged in as, once logged in. */
  caller: () => resource.ID | undefined;
}

// Whether the caller can see every policy of a role. A caller that cannot sees only
// part of them, so a verdict from them is not a real answer.
interface Visibility {
  done: Promise<void>;
  passed?: boolean;
}

/**
 * The cached read surface for permission checks, answering {@link GrantedQuery}
 * questions against the cached policies of the grantee's role. Snapshot reads memoize
 * the verdict per query object, so render-hot callers pay a policy evaluation only when
 * the policies actually change.
 */
export class Granted {
  private readonly policies: policy.Client;
  private readonly caller: () => resource.ID | undefined;
  private readonly visibility = new Map<string, Visibility>();
  private readonly queries = new Map<string, policy.RetrieveMultipleParams>();
  private readonly verdicts = new WeakMap<GrantedQuery, Verdict>();

  constructor(cfg: GrantedConfig) {
    this.policies = cfg.policies;
    this.caller = cfg.caller;
  }

  // Returns null when the grantee is the caller, who can always see its own policies.
  // Checks once per caller and role whether the caller can see every policy of the
  // grantee's role.
  private visibilityOf(grantee: Grantee): Visibility | null {
    const caller = this.caller();
    if (caller?.type === user.TYPE_RESOURCE_ID.type && caller.key === grantee.key)
      return null;
    const id = `${caller?.type}:${caller?.key}:${grantee.role}`;
    return map.getOrInsert(this.visibility, id, () => {
      const v: Visibility = { done: this.checkVisibility(caller, grantee.role) };
      v.done.then(
        () => (v.passed = true),
        (e: unknown) => {
          v.passed = false;
          if (!AccessDeniedError.matches(e)) this.visibility.delete(id);
        },
      );
      return v;
    });
  }

  private async checkVisibility(
    caller: resource.ID | undefined,
    role: Grantee["role"],
  ): Promise<void> {
    if (caller != null) {
      const own = await this.policies.retrieve({ subjects: [caller] });
      if (
        own.some((p) => p.role === role) ||
        allowRequest(
          { subject: caller, objects: policy.TYPE_RESOURCE_ID, action: "retrieve" },
          own,
        )
      )
        return;
    }
    throw new AccessDeniedError(
      "cannot answer for another user without permission to retrieve every policy",
    );
  }

  // A stable query per role keeps repeat reads on the retriever's memo.
  private queryFor({ role }: Grantee): policy.RetrieveMultipleParams {
    return map.getOrInsert(this.queries, role, () => ({ roles: [role] }));
  }

  private evaluate(
    grantee: Grantee,
    q: GrantedQuery,
    policies: policy.Policy[],
  ): boolean {
    const subject: resource.ID = user.resourceID(grantee.key);
    return allowRequest({ subject, objects: q.objects, action: q.action }, policies);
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
   * until the check that the caller can see every policy of the grantee's role passes,
   * and retrieve throws {@link AccessDeniedError} when it fails.
   */
  watch(grantee: Grantee, q: GrantedQuery): query.Live<boolean> {
    const policies = this.policies.watch(this.queryFor(grantee));
    const verdictOf = (
      window: query.list.Window<policy.Policy, unknown> | undefined,
    ) => (window == null ? undefined : this.verdict(grantee, q, window.records));
    const hidden = (): boolean => {
      const v = this.visibilityOf(grantee);
      return v != null && v.passed !== true;
    };
    return {
      retrieve: async (options) => {
        const { records } = await policies.retrieve(options);
        await this.visibilityOf(grantee)?.done;
        return this.verdict(grantee, q, records);
      },
      getCached: () => (hidden() ? undefined : verdictOf(policies.getCached())),
      onChange: (handler) => {
        let prev = hidden() ? undefined : verdictOf(policies.getCached());
        const emit = (window?: query.list.Window<policy.Policy, unknown>) => {
          if (hidden()) return;
          const next = verdictOf(window ?? policies.getCached());
          if (next == null || next === prev) return;
          prev = next;
          handler(next);
        };
        this.visibilityOf(grantee)?.done.then(
          () => emit(),
          () => {},
        );
        return policies.onChange(emit);
      },
    };
  }

  private verdict(
    grantee: Grantee,
    q: GrantedQuery,
    policies: policy.Policy[],
  ): boolean {
    const held = this.verdicts.get(q);
    if (
      held != null &&
      held.policies === policies &&
      held.key === grantee.key &&
      held.role === grantee.role
    )
      return held.verdict;
    const verdict = this.evaluate(grantee, q, policies);
    const { key, role } = grantee;
    this.verdicts.set(q, { key, role, policies, verdict });
    return verdict;
  }
}
