// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { binary, zip } from "@synnaxlabs/x";
import * as z from "zod";

import { sizeChecked, ValidationError } from "@/errors";
import { imex } from "@/imex";
import { impact } from "@/impact";
import type { project } from "@/project";

/** The text of files, by their paths from the root of a tree. */
export type Files = Record<string, string>;

/** The files of one unit of a tree: one project, or the records in no project. */
export interface Unit {
  /**
   * path is the folder of the project in the tree, such as "projects/stand 3", or an
   * empty string for the records in no project.
   */
  path: string;
  /**
   * project is the project that the files belong to, as {@link Client.find} finds it.
   * Absent for the records in no project, and with newProject.
   */
  project?: project.Key;
  /** newProject tells whether the apply makes a new project for the files. */
  newProject?: boolean;
  /** commit is the full hash of the commit that holds the files. */
  commit: string;
  /** files are the files of the unit at commit, and the synnax.json of the tree. */
  files: Files;
  /**
   * base is what the unit applied last. Without it, the plan deletes nothing, and each
   * difference is a conflict.
   */
  base?: Base;
}

/** What a unit applied last. */
export interface Base {
  /** commit is the hash of the commit, as {@link Client.find} returns it. */
  commit: string;
  /** files are the files at commit in the folder that the unit had then. */
  files: Files;
}

/** The picks of {@link Client.plan}. */
export interface PlanOptions {
  /** picks are the picks for the lines of the plan, at most one for each path. */
  picks?: impact.UnitPick[];
  /** holderPicks are the picks for the records that hold a deleted one. */
  holderPicks?: impact.Pick[];
}

/** The picks and the token of {@link Client.apply}. */
export interface ApplyOptions extends PlanOptions {
  /** token is the token of the plan that the caller saw. */
  token: string;
}

/** The units that {@link Client.export} writes. */
export interface ExportOptions {
  /** projects are the projects to write. */
  projects?: project.Key[];
  /** global tells whether to write the records in no project. */
  global?: boolean;
}

/** The inputs of a {@link Client}. */
export interface ClientConfig {
  /** unary finds the project of a unit, and retrieves the schemas. */
  unary: UnaryClient;
  /** file moves the files of a tree with no time limit, and makes one attempt. */
  file: FileTransport;
}

const toSources = (folder: string, files: Files): zip.Source[] =>
  Object.entries(files).map(([path, text]) => ({
    path: `${folder}/${path}`,
    read: async () => new Blob([text]),
  }));

/**
 * Writes the records of the Core to the files of a tree, and applies those files back.
 * It reads no disk and no Git repository, so the caller brings the text of the files.
 */
export class Client {
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
  }

  /**
   * Returns the records of the Core as the files of a tree, with one JSON file per
   * record, and the links that the files leave out. With no options, the files hold
   * every record. Throws a `NotFoundError` when a project does not exist, and an
   * `AccessDeniedError` when the caller cannot retrieve one of the records, or a record
   * that a file links to.
   */
  async export({
    projects = [],
    global = false,
  }: ExportOptions = {}): Promise<imex.ExportedFiles> {
    const stream = await this.cfg.file.download(
      "/impact/tree/export",
      { projects, global },
      impact.treeExportRequestZ,
      { encoding: "JSON" },
    );
    const body = await new Response(stream).arrayBuffer();
    return binary.JSON_CODEC.decode(body, imex.exportedFilesZ);
  }

  /**
   * Returns the text of one JSON Schema for every JSON file of a tree, in the form
   * that {@link export} writes with this version of the Core. An editor can use it to
   * check a file as a person types.
   */
  async schema(): Promise<string> {
    const { text } = await this.cfg.unary.send(
      "/impact/tree/schema",
      undefined,
      z.void(),
      impact.treeSchemaResponseZ,
    );
    return text;
  }

  /**
   * Returns the project that the files in the folder path belong to, and the commit
   * that the unit applied last with the folder that it had then. When the Core cannot
   * tell the project, the response has none, and its candidates are the projects that
   * the files most likely belong to.
   */
  async find(
    req: z.input<typeof impact.unitFindRequestZ>,
  ): Promise<impact.UnitFindResponse> {
    return await this.cfg.unary.send(
      "/impact/unit/find",
      req,
      impact.unitFindRequestZ,
      impact.unitFindResponseZ,
    );
  }

  /**
   * Returns what an apply of unit does with the picks of options. Writes nothing.
   * Throws a {@link ValidationError} when a file cannot be applied, two picks name one
   * path or record, or the folder of a project comes with neither a project nor
   * newProject, a `TooLargeError` when the files are too large for one request, and an
   * `AccessDeniedError` when the plan holds a record that the caller cannot retrieve.
   */
  async plan(unit: Unit, options: PlanOptions = {}): Promise<impact.UnitPlan> {
    const params = impact.unitPlanParamsZ.parse(toParams(unit, options));
    return await this.send("/impact/unit/plan", unit, params, impact.unitPlanParamsZ);
  }

  /**
   * Makes the records of the Core match the files of unit, with the picks of options,
   * in one transaction, and returns the plan that it applied. It deploys nothing: a
   * running task goes on with its old config. It stops a running task that it deletes.
   * Throws what {@link plan} throws, a `PlanChangedError` before any write when the
   * plan is no longer the one that the token names, a {@link ValidationError} when a
   * line of the plan needs a pick, and an `AccessDeniedError` when the caller cannot
   * make each change.
   *
   * The records that it changes reach the cache of this client through the change
   * stream, so a read right after it can return a record as it was.
   */
  async apply(
    unit: Unit,
    { token, ...options }: ApplyOptions,
  ): Promise<impact.UnitPlan> {
    const params = impact.unitApplyParamsZ.parse({ ...toParams(unit, options), token });
    return await this.send("/impact/unit/apply", unit, params, impact.unitApplyParamsZ);
  }

  private async send(
    target: string,
    { files, base }: Unit,
    params: impact.UnitPlanParams,
    paramsSchema: z.ZodType,
  ): Promise<impact.UnitPlan> {
    const archive = zip.create(
      [
        {
          path: "params.json",
          read: async () => binary.JSON_CODEC.encode(params, paramsSchema),
        },
        ...toSources("files", files),
        ...toSources("base", base?.files ?? {}),
      ],
      { compressed: true },
    );
    // Not every engine streams the body of a request.
    const body = await new Response(archive).blob();
    return await sizeChecked(
      async () =>
        await this.cfg.file.upload(target, body, { encoding: "ZIP" }, impact.unitPlanZ),
      "unit",
    );
  }
}

const toParams = (
  { path, project, newProject = false, commit, base }: Unit,
  { picks = [], holderPicks }: PlanOptions,
): z.input<typeof impact.unitPlanParamsZ> => {
  if (path !== "" && project == null && !newProject)
    throw new ValidationError(`${path} needs a project, or newProject`);
  const paths = new Set<string>();
  for (const { path } of picks) {
    if (paths.has(path)) throw new ValidationError(`two picks for the path ${path}`);
    paths.add(path);
  }
  return {
    path,
    project,
    commit,
    baseCommit: base?.commit,
    picks,
    holderPicks: impact.wirePicks(holderPicks),
  };
};
