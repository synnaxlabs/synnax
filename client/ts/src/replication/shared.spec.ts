// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { replication } from "@/replication";

const ENGINE = uuid.create();
const RULE: replication.PreviewInput = { link: uuid.create(), everything: true };
const MADE: replication.ProjectTarget = { type: "made", name: "Engine" };

const answer = (
  to: replication.ProjectTarget,
  project?: string,
): replication.ProjectPreview => ({
  project,
  name: "Engine",
  channels: 1,
  to,
  taken: 0,
});

/** A sender whose Core has the given paths in each of its projects. */
const createSender = (
  paths: string[],
  ...answers: replication.ProjectPreview[]
): replication.PathSender => {
  const client = new replication.Client({
    unary: { send: vi.fn() },
  } as unknown as replication.ClientConfig);
  vi.spyOn(client, "previewPaths").mockImplementation(async (_, projects) =>
    projects.map((project) => ({ project: project ?? undefined, paths })),
  );
  return { client: { replication: client }, rule: RULE, answers };
};

describe("sharedPaths", () => {
  it("should find the paths that two Cores have in one project", async () => {
    const senders = [
      createSender(["Pump.speed", "Pump.flow", "a"], answer(MADE, ENGINE)),
      createSender(["Pump.temp"], answer(MADE, ENGINE)),
      createSender(["b", "Pump.flow", "Pump.speed"], answer(MADE, ENGINE)),
    ];
    await expect(replication.sharedPaths(senders)).resolves.toEqual([
      { to: MADE, count: 2, first: "Pump.flow", senders: [0, 2] },
    ]);
  });

  it("should allow two Cores in one project with other paths", async () => {
    const senders = [
      createSender(["Pump.speed"], answer(MADE, ENGINE)),
      createSender(["Pump.flow"], answer(MADE, ENGINE)),
    ];
    await expect(replication.sharedPaths(senders)).resolves.toEqual([]);
  });

  it("should compare the Global tier too", async () => {
    const to: replication.ProjectTarget = { type: "global" };
    const senders = [createSender(["a"], answer(to)), createSender(["a"], answer(to))];
    await expect(replication.sharedPaths(senders)).resolves.toEqual([
      { to, count: 1, first: "a", senders: [0, 1] },
    ]);
  });

  it("should ask no Core when each project gets copies of one", async () => {
    const existing = (): replication.ProjectTarget => ({
      type: "existing",
      key: uuid.create(),
      name: "Engine",
    });
    const senders = [
      createSender(["a"], answer(MADE, ENGINE), answer({ type: "gone" })),
      createSender(["a"], answer(existing(), ENGINE), answer({ type: "gone" })),
      createSender(["a"], answer(existing(), ENGINE)),
    ];
    await expect(replication.sharedPaths(senders)).resolves.toEqual([]);
    for (const { client } of senders)
      expect(client.replication.previewPaths).not.toHaveBeenCalled();
  });

  it("should not count a path that one Core alone has twice", async () => {
    const senders = [
      createSender(["a"], answer(MADE, ENGINE), answer(MADE, uuid.create())),
      createSender(["b"], answer(MADE, ENGINE)),
    ];
    await expect(replication.sharedPaths(senders)).resolves.toEqual([]);
  });

  it("should fail when a Core does not answer", async () => {
    const broken = createSender([], answer(MADE, ENGINE));
    vi.spyOn(broken.client.replication, "previewPaths").mockRejectedValue(
      new Error("no answer"),
    );
    await expect(
      replication.sharedPaths([createSender(["a"], answer(MADE, ENGINE)), broken]),
    ).rejects.toThrow("no answer");
  });
});
