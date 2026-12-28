// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { gitRemote } from "@/git/remote";
import { gitUnit } from "@/git/unit";

const PUSH_ENDPOINT = "/git/push";

const pushResZ = z.object({ push: gitRemote.pushZ });

/** Client groups the clients of the Git resources, and pushes to the Git remote. */
export class Client {
  readonly remotes: gitRemote.Client;
  readonly units: gitUnit.Client;
  private readonly unary: UnaryClient;

  constructor(cfg: gitRemote.ClientConfig) {
    this.remotes = new gitRemote.Client(cfg);
    this.units = new gitUnit.Client(cfg);
    this.unary = cfg.unary;
  }

  /**
   * Pushes the commits of the Core to the Git remote, with the caller as the author.
   * When the branch on the Git host has other commits, the Core merges them first. When
   * both sides changed the same file, or the host protects the branch, the commits go
   * to a new branch.
   * @returns What became of the push.
   * @throws {NotFoundError} if the Core has no Git remote.
   * @throws {AccessDeniedError} if the caller cannot update the Git remote.
   */
  async push(): Promise<gitRemote.Push> {
    const { push } = await this.unary.send(
      PUSH_ENDPOINT,
      undefined,
      z.void(),
      pushResZ,
    );
    return push;
  }
}
