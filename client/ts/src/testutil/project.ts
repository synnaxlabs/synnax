// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, type patch } from "@synnaxlabs/x";
import { expect } from "vitest";

import type Synnax from "@/client";
import type { project } from "@/project";

interface ProjectRecords<K> {
  retrieve(params: { key: K }): Promise<{ project?: project.Key }>;
  retrieve(params: { where: { projects: project.Key[] } }): Promise<Array<{ key: K }>>;
  dispatch(key: K, actions: patch.Action[]): Promise<void>;
}

export interface ProjectMoveParams<K> {
  client: Synnax;
  records: ProjectRecords<NoInfer<K>>;
  key: K;
}

/**
 * Moves the Core-wide record into a new project and back out. The record shows the
 * project, and retrieval by project agrees.
 */
export const expectProjectMove = async <K>({
  client,
  records,
  key,
}: ProjectMoveParams<K>): Promise<void> => {
  const { key: project } = await client.projects.create({
    name: `stand_3 ${id.create()}`,
  });
  const inProject = async () =>
    (await records.retrieve({ where: { projects: [project] } })).map((r) => r.key);
  expect(await inProject()).toEqual([]);
  await records.dispatch(key, [
    { type: "set", set: { path: ["project"], value: project, guards: [] } },
  ]);
  expect((await records.retrieve({ key })).project).toEqual(project);
  expect(await inProject()).toEqual([key]);
  await records.dispatch(key, [
    { type: "remove", remove: { path: [], key: "project", guards: [] } },
  ]);
  expect((await records.retrieve({ key })).project).toBeUndefined();
  expect(await inProject()).toEqual([]);
};
