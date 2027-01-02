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
import { impact } from "@/impact";
import { project } from "@/project";
import type { tree } from "@/tree";

const COMMIT_ENDPOINT = "/git/commit";
const PUSH_ENDPOINT = "/git/push";
const PLAN_PULL_ENDPOINT = "/impact/pull/plan";
const PULL_ENDPOINT = "/impact/pull/apply";
const PLAN_RESTORE_ENDPOINT = "/impact/restore/plan";
const RESTORE_ENDPOINT = "/impact/restore/apply";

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

/**
 * What a pull applies: the files of one unit on the branch that the Core follows. With
 * neither a project nor a path, the unit is the Global tier.
 */
export interface Pull {
  /** The key of the project to pull. */
  project?: project.Key;
  /**
   * The folder to pull in the tree on the branch, such as "projects/stand 3". When
   * absent, the Core finds the folder of the project. With a path alone, the Core finds
   * the project that the folder belongs to.
   */
  path?: string;
  /**
   * The full hash of the commit to pull, which the branch must hold. When absent, the
   * Core fetches the branch and takes its head.
   */
  commit?: string;
  /**
   * Whether to make a new project when the Core has none that the files belong to. The
   * plan of a new project needs no yes, and its candidates are the projects that the
   * files may belong to.
   */
  newProject?: boolean;
  /**
   * Whether to pull as if the unit never applied a commit: the plan deletes nothing,
   * and each difference is a conflict.
   */
  noBase?: boolean;
}

/**
 * What a restore applies: the files of one unit at a commit. With neither a project nor
 * a folder, the unit is the Global tier.
 */
export interface Restore {
  /** The full hash of the commit to restore, which the branch does not need to hold. */
  commit: string;
  /** The key of the project to restore. */
  project?: project.Key;
  /**
   * The folder of the unit at the commit from the root of the repository, as the
   * configuration of a range holds it. When absent, the Core finds the unit below the
   * folder that it follows. The folder of a project alone makes a new project.
   */
  folder?: string;
  /**
   * Whether to make a new project for the folder of a project when there is no project
   * key. The plan of a new project needs no yes.
   */
  newProject?: boolean;
}

/** The inputs of a {@link Client}. */
export interface ClientConfig extends gitRemote.ClientConfig {
  /** unaryNoRetry sends a pull or a restore, which must make one attempt. */
  unaryNoRetry: UnaryClient;
}

/**
 * Client groups the clients of the Git resources, commits, pushes, pulls, and restores.
 */
export class Client {
  readonly changes: gitUnit.ChangesClient;
  readonly remotes: gitRemote.Client;
  readonly units: gitUnit.Client;
  private readonly unary: UnaryClient;
  private readonly unaryNoRetry: UnaryClient;

  constructor(cfg: ClientConfig) {
    this.changes = new gitUnit.ChangesClient(cfg.unary);
    this.remotes = new gitRemote.Client(cfg);
    this.units = new gitUnit.Client(cfg);
    this.unary = cfg.unary;
    this.unaryNoRetry = cfg.unaryNoRetry;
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

  /**
   * Returns what a pull of one unit does with the picks of options. Writes nothing.
   * @param pull - Names the unit. To plan again with picks, give the commit of the plan
   * before, so that a later commit on the branch changes nothing.
   * @throws {ValidationError} if a file cannot be applied, if the commit is not on the
   * branch, if the folder holds no project, or if two picks name one path or record.
   * @throws {Error} if the commit is not a full hash.
   * @throws {PlanChangedError} if the unit applied or pushed a later commit of the
   * branch than the one of the pull, since a pull never goes back.
   * @throws {NotFoundError} if the Core has no Git remote, if the project does not
   * exist, if the branch has no tree or no folder of the project, or if the Core cannot
   * get the commit that the unit applied last.
   * @throws {AccessDeniedError} if the caller cannot write the commit of the unit, or
   * cannot retrieve a record of the plan.
   */
  async planPull(
    pull: Pull = {},
    { picks, holderPicks }: tree.PlanOptions = {},
  ): Promise<impact.PullPlan> {
    return await this.unary.send(
      PLAN_PULL_ENDPOINT,
      {
        ...pull,
        picks: impact.onePerPath(picks),
        holderPicks: impact.wirePicks(holderPicks),
      },
      impact.pullPlanRequestZ,
      impact.pullPlanZ,
    );
  }

  /**
   * Pulls one unit: makes its records match its files on the branch, with the picks of
   * options, in one transaction, and returns the plan that it applied. It deploys
   * nothing: a running task goes on with its old config. It stops a running task that
   * it deletes. It makes one attempt, with no retry.
   *
   * The records that it changes reach the cache of this client through the change
   * stream, so a read right after it can return a record as it was.
   * @param pull - Names the unit, with the commit of the plan that the caller saw.
   * @throws {PlanChangedError} if the plan is no longer the one that the token names,
   * before any write.
   * @throws {ValidationError} if a line of the plan needs a pick, if the Core has no
   * project that the files belong to and newProject is not set, and in each case in
   * which {@link planPull} throws it.
   * @throws {Error} if the commit is not a full hash.
   * @throws {NotFoundError} in each case in which {@link planPull} throws it.
   * @throws {AccessDeniedError} if the caller cannot make each change.
   */
  async pull(
    pull: Pull,
    { token, picks, holderPicks }: tree.ApplyOptions,
  ): Promise<impact.PullPlan> {
    return await this.unaryNoRetry.send(
      PULL_ENDPOINT,
      {
        ...pull,
        token,
        picks: impact.onePerPath(picks),
        holderPicks: impact.wirePicks(holderPicks),
      },
      impact.pullApplyRequestZ,
      impact.pullPlanZ,
    );
  }

  /**
   * Returns what a restore of one unit does with the picks of options. Writes nothing.
   * A restore takes the records of the unit back to how the commit has them. Each line
   * takes the old file by default, also over a change that no commit holds, and
   * lostEdits says how many do. A pick of "keep" leaves a record as it is.
   * @param restore - Names the unit and the commit.
   * @throws {ValidationError} if a file cannot be applied, if the folder is not the one
   * of a unit, if two picks name one path or record, or if the caller is not a user.
   * @throws {Error} if the commit is not a full hash.
   * @throws {PullFirstError} if the branch has another change of a file that the
   * restore changes.
   * @throws {NotFoundError} if the Core has no Git remote, if the project does not
   * exist, if the commit has no tree or no folder of the project, or if the Core cannot
   * get the commit or the one that the unit applied last.
   * @throws {AccessDeniedError} if the caller cannot write the commit of the unit, or
   * cannot retrieve a record of the plan or one that it links to.
   */
  async planRestore(
    restore: Restore,
    { picks, holderPicks }: tree.PlanOptions = {},
  ): Promise<impact.RestorePlan> {
    return await this.unary.send(
      PLAN_RESTORE_ENDPOINT,
      {
        ...restore,
        picks: impact.onePerPath(picks),
        holderPicks: impact.wirePicks(holderPicks),
      },
      impact.restorePlanRequestZ,
      impact.restorePlanZ,
    );
  }

  /**
   * Restores one unit with the picks of options, and commits the files that change with
   * the caller as the author, in one transaction. It returns the plan that it applied,
   * with the hash of the commit, which stays in the Core until a push. A record that
   * comes back gets a new key. It deploys nothing: a running task goes on with its old
   * config. It stops a running task that it deletes. It makes one attempt, with no
   * retry.
   *
   * The records that it changes reach the cache of this client through the change
   * stream, so a read right after it can return a record as it was.
   * @param restore - Names the unit and the commit, as for the plan.
   * @throws {PlanChangedError} if the plan is no longer the one that the token names,
   * before any write.
   * @throws {ValidationError} if a line of the plan needs a pick, if the folder is the
   * one of a project and neither project nor newProject is set, and in each case in
   * which {@link planRestore} throws it.
   * @throws {Error} if the commit is not a full hash.
   * @throws {PullFirstError} in each case in which {@link planRestore} throws it.
   * @throws {NotFoundError} in each case in which {@link planRestore} throws it.
   * @throws {AccessDeniedError} if the caller cannot make each change.
   */
  async restore(
    restore: Restore,
    { token, picks, holderPicks }: tree.ApplyOptions,
  ): Promise<impact.RestorePlan> {
    return await this.unaryNoRetry.send(
      RESTORE_ENDPOINT,
      {
        ...restore,
        token,
        picks: impact.onePerPath(picks),
        holderPicks: impact.wirePicks(holderPicks),
      },
      impact.restoreApplyRequestZ,
      impact.restorePlanZ,
    );
  }
}
