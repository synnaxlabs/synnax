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
import { project } from "@/project";

const COMMIT_ENDPOINT = "/git/commit";
const PUSH_ENDPOINT = "/git/push";

const commitReqZ = z.object({
  project: project.keyZ.optional(),
  paths: z.string().array().optional(),
  message: z.string(),
});
const commitResZ = z.object({ commit: z.string() });
const pushResZ = z.object({ push: gitRemote.pushZ });

export interface CommitOptions {
  /** The key of the project to commit. With none, the Core commits the Global tier. */
  project?: project.Key;
  /**
   * The files to commit, as `changes.retrieve` gives them. When absent, the Core
   * commits each added and changed file, and refuses when the caller cannot see one of
   * them. An empty list commits nothing. A removed file stays in Git unless its path is
   * here.
   */
  paths?: string[];
}

/** Client groups the clients of the Git resources, commits, and pushes. */
export class Client {
  readonly changes: gitUnit.ChangesClient;
  readonly remotes: gitRemote.Client;
  readonly units: gitUnit.Client;
  private readonly unary: UnaryClient;

  constructor(cfg: gitRemote.ClientConfig) {
    this.changes = new gitUnit.ChangesClient(cfg.unary);
    this.remotes = new gitRemote.Client(cfg);
    this.units = new gitUnit.Client(cfg);
    this.unary = cfg.unary;
  }

  /**
   * Commits what the Core changed in one project, or in the Global tier, with the
   * caller as the author. The commit stays in the Core until a push.
   * @param message - Says what changed.
   * @returns The hash of the commit, or of the last one when there is no change.
   * @throws {PullFirstError} if Git has another change of a file since the last commit
   * of the project. The Core then commits nothing.
   * @throws {ValidationError} if the message is empty, or a path has no change.
   * @throws {NotFoundError} if the project does not exist, or the Core has no Git
   * remote.
   * @throws {AccessDeniedError} if the caller cannot commit the project, or cannot
   * retrieve a record of the commit or a record that one links to.
   */
  async commit(message: string, options: CommitOptions = {}): Promise<string> {
    const { commit } = await this.unary.send(
      COMMIT_ENDPOINT,
      { message, ...options },
      commitReqZ,
      commitResZ,
    );
    return commit;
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
