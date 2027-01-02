// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Client, PreviewInput } from "@/replication/client";
import type { ProjectPreview, ProjectTarget } from "@/replication/types.gen";

/** What one Core would send. */
export interface PathSender {
  /** A client of the Core that sends, as `client.links.open` returns it. */
  client: { replication: Pick<Client, "previewPaths"> };
  /** The rule that the Core would get. */
  rule: PreviewInput;
  /** What {@link Client.previewProjects} answers on that Core for the rule. */
  answers: ProjectPreview[];
}

/** A project in which several Cores would write to the same paths. */
export interface SharedPaths {
  /** The project on the Core that gets the copies. */
  to: ProjectTarget;
  /** How many paths more than one Core has. */
  count: number;
  /** The first of these paths. It starts below the project. */
  first: string;
  /** The positions of the Cores that have one of these paths, in ascending order. */
  senders: number[];
}

const targetID = (to: ProjectTarget): string | undefined => {
  switch (to.type) {
    case "global":
      return "global";
    case "made":
      return `made:${to.name}`;
    case "existing":
      return `existing:${to.key}`;
    case "gone":
      return undefined;
  }
};

interface Shared {
  to: ProjectTarget;
  /** The projects that go to the target, by the position of their Core. */
  from: Map<number, ProjectPreview[]>;
}

/**
 * Returns the paths that more than one Core would write to: one entry for each project
 * with such a path. Two Cores can share a project, but only one of them can have a
 * path.
 *
 * It asks a Core for its paths only when another one has copies for the same project.
 * It compares the new rules with each other. What is stored already shows in
 * {@link Client.previewProjects}. It does not compare a channel of one Core with a
 * folder of another, or the top of the Global tier with the top of a project.
 * @throws {AccessDeniedError} if the caller may not read what a rule copies.
 * @throws {LinkDownError} if the link to one of the Cores is down.
 */
export const sharedPaths = async (senders: PathSender[]): Promise<SharedPaths[]> => {
  const targets = new Map<string, Shared>();
  senders.forEach(({ answers }, i) => {
    for (const answer of answers) {
      const id = targetID(answer.to);
      if (id == null) continue;
      const target = targets.get(id) ?? { to: answer.to, from: new Map() };
      target.from.set(i, [...(target.from.get(i) ?? []), answer]);
      targets.set(id, target);
    }
  });
  const shared = [...targets.values()].filter(({ from }) => from.size > 1);
  const paths = await Promise.all(
    senders.map(async ({ client, rule }, i) => {
      const projects = shared.flatMap(({ from }) =>
        (from.get(i) ?? []).map(({ project }) => project ?? null),
      );
      if (projects.length === 0) return new Map<string | null, string[]>();
      const answers = await client.replication.previewPaths(rule, projects);
      return new Map(answers.map((a) => [a.project ?? null, a.paths]));
    }),
  );
  return shared.flatMap(({ to, from }) => {
    const holders = new Map<string, number>();
    const both = new Set<string>();
    const cores = new Set<number>();
    for (const [i, answers] of from)
      for (const { project } of answers)
        for (const path of paths[i].get(project ?? null) ?? []) {
          const holder = holders.get(path);
          if (holder == null) holders.set(path, i);
          else if (holder !== i) {
            both.add(path);
            cores.add(holder).add(i);
          }
        }
    const [first] = both;
    if (first == null) return [];
    const senders = [...cores].sort((a, b) => a - b);
    return [{ to, count: both.size, first, senders }];
  });
};
