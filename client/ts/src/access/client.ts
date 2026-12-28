// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";

import { Granted } from "@/access/granted";
import { policy } from "@/access/policy";
import { role } from "@/access/role";
import type { auth } from "@/auth";
import type { query } from "@/query";
import type { resource } from "@/resource";
import type { user } from "@/user";

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  users: user.Client;
  /** Returns the subject the client logged in as, once logged in. */
  caller: () => resource.ID | undefined;
  /** Returns the scope that narrows the session of the client, if one does. */
  scope: () => auth.Scope | undefined;
}

export class Client {
  readonly policies: policy.Client;
  readonly roles: role.Client;
  readonly granted: Granted;

  constructor(cfg: ClientConfig) {
    this.policies = new policy.Client(cfg);
    this.roles = new role.Client(cfg);
    this.granted = new Granted({
      policies: this.policies,
      caller: cfg.caller,
      scope: cfg.scope,
    });
  }
}
