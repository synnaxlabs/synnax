// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { git } from "@/git";
import type { impact } from "@/impact";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

const PROJECT = "3f9f1f6e-3b57-4c0e-9d5a-6c1c1d0c7f11";
const COMMIT = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e";
const NOT_FULL_HASHES = [
  ["the short form", COMMIT.slice(0, 10)],
  ["capitals", COMMIT.toUpperCase()],
  ["a space", `${COMMIT} `],
  ["no text", ""],
];

// The test Core has no Git host, so these specs answer the requests. Each request and
// response passes its schema, as it does on the wire.
const answering = (res: unknown) => {
  const cache = new query.Cache({ openStreamer: async () => new PushStreamer() });
  onTestFinished(async () => await cache.close());
  const requests: [target: string, req: unknown][] = [];
  const send = async (
    target: string,
    req: unknown,
    reqZ: z.ZodType,
    resZ: z.ZodType,
  ) => {
    requests.push([target, reqZ.parse(req)]);
    return resZ.parse(res);
  };
  const unary = { send: vi.fn().mockImplementation(send), use: vi.fn() };
  const unaryNoRetry = { send: vi.fn().mockImplementation(send), use: vi.fn() };
  const client = new git.Client({ unary, unaryNoRetry, cache });
  return { client, requests, unaryNoRetry };
};

describe("git.Client", () => {
  describe("changes", () => {
    it("should return the changed files of each unit", async () => {
      const units: git.unit.Changes[] = [
        {
          files: [
            {
              path: "colors/colors.json",
              kind: "changed",
              records: [{ type: "color", key: PROJECT }],
              conflict: false,
            },
          ],
        },
        {
          project: PROJECT,
          files: [
            {
              path: "projects/rig/logs/events.json",
              kind: "removed",
              records: [],
              conflict: true,
            },
          ],
        },
      ];
      const { client, requests } = answering({ units });
      expect(await client.changes.retrieve()).toEqual(units);
      expect(requests).toEqual([["/git/change/retrieve", undefined]]);
    });
  });

  describe("commit", () => {
    it.each<[string, git.CommitOptions | undefined, object]>([
      ["the Global tier with no options", undefined, {}],
      ["a project", { project: PROJECT }, { project: PROJECT }],
      [
        "the files of the paths",
        { project: PROJECT, paths: ["projects/rig/logs/events.json"] },
        { project: PROJECT, paths: ["projects/rig/logs/events.json"] },
      ],
      [
        "no file of an empty list",
        { project: PROJECT, paths: [] },
        { project: PROJECT, paths: [] },
      ],
    ])("should commit %s", async (_, options, req) => {
      const { client, requests } = answering({ commit: COMMIT });
      expect(await client.commit("Change the rig", options)).toBe(COMMIT);
      expect(requests).toEqual([
        ["/git/commit", { message: "Change the rig", ...req }],
      ]);
    });
  });

  describe("push", () => {
    it.each<git.remote.Push>([
      { type: "up_to_date" },
      { type: "pushed", commit: COMMIT },
      {
        type: "conflict",
        branch: "synnax/3b4fcf4924",
        files: ["channels/pumps.json"],
      },
      {
        type: "refused",
        branch: "synnax/3b4fcf4924",
        pullRequestUrl: "https://github.com/fridge/rig/pull/new/synnax/3b4fcf4924",
        message: "GH006: Protected branch.",
      },
    ])("should return a push of type $type", async (push) => {
      const { client, requests } = answering({ push });
      expect(await client.push()).toEqual(push);
      expect(requests).toEqual([["/git/push", undefined]]);
    });
  });

  describe("pull", () => {
    const PLAN: impact.PullPlan = {
      project: PROJECT,
      lines: [],
      holders: { entries: [], kept: 0, token: "", records: [] },
      token: "5e",
      path: "projects/rig",
      commit: COMMIT,
      candidates: [],
    };
    const PICKS: impact.UnitPick[] = [{ path: "logs/events.json", choice: "apply" }];
    const HOLDER: impact.Pick = {
      record: { type: "schematic", key: PROJECT },
      effect: "delete",
    };
    const NOTHING = {
      path: "",
      newProject: false,
      noBase: false,
      picks: [],
      holderPicks: {},
    };

    it.each<[string, git.Pull | undefined, object]>([
      ["the Global tier with no options", undefined, NOTHING],
      ["a project", { project: PROJECT }, { ...NOTHING, project: PROJECT }],
      [
        "a folder into a new project at a commit with no base",
        { path: "projects/rig", commit: COMMIT, newProject: true, noBase: true },
        {
          ...NOTHING,
          path: "projects/rig",
          commit: COMMIT,
          newProject: true,
          noBase: true,
        },
      ],
    ])("should plan a pull of %s", async (_, pull, req) => {
      const { client, requests } = answering(PLAN);
      expect(await client.planPull(pull)).toEqual(PLAN);
      expect(requests).toEqual([["/impact/pull/plan", req]]);
    });

    it("should pull once with the token and the picks of the plan", async () => {
      const { client, requests, unaryNoRetry } = answering(PLAN);
      const pull = { project: PROJECT, commit: COMMIT };
      const options = { picks: PICKS, holderPicks: [HOLDER] };
      await client.planPull(pull, options);
      expect(await client.pull(pull, { ...options, token: "5e" })).toEqual(PLAN);
      const req = {
        ...NOTHING,
        ...pull,
        picks: PICKS,
        holderPicks: { [`schematic:${PROJECT}`]: "delete" },
      };
      expect(requests).toEqual([
        ["/impact/pull/plan", req],
        ["/impact/pull/apply", { ...req, token: "5e" }],
      ]);
      expect(unaryNoRetry.send).toHaveBeenCalledTimes(1);
    });

    it("should refuse two picks for one path before any request", async () => {
      const { client, requests } = answering(PLAN);
      const picks = [...PICKS, ...PICKS];
      await expect(client.planPull({}, { picks })).rejects.toThrow(
        "two picks for the path logs/events.json",
      );
      await expect(client.pull({}, { picks, token: "5e" })).rejects.toThrow(
        "two picks for the path logs/events.json",
      );
      expect(requests).toEqual([]);
    });

    it.each(NOT_FULL_HASHES)(
      "should refuse %s of a hash before any request",
      async (_, commit) => {
        const { client, requests } = answering(PLAN);
        await expect(client.planPull({ commit })).rejects.toThrow(
          "must be a full commit hash",
        );
        await expect(client.pull({ commit }, { token: "5e" })).rejects.toThrow(
          "must be a full commit hash",
        );
        expect(requests).toEqual([]);
      },
    );
  });

  describe("restore", () => {
    const PLAN: impact.RestorePlan = {
      project: PROJECT,
      lines: [],
      holders: { entries: [], kept: 0, token: "", records: [] },
      token: "5e",
      folder: "config/projects/rig",
      commit: COMMIT,
      baseCommit: COMMIT,
      lostEdits: 2,
    };
    const PICKS: impact.UnitPick[] = [{ path: "logs/events.json", choice: "keep" }];
    const HOLDER: impact.Pick = {
      record: { type: "schematic", key: PROJECT },
      effect: "delete",
    };
    const GLOBAL = { commit: COMMIT, newProject: false, picks: [], holderPicks: {} };

    it.each<[string, git.Restore, object]>([
      ["the Global tier with no options", { commit: COMMIT }, GLOBAL],
      [
        "a project",
        { commit: COMMIT, project: PROJECT },
        { ...GLOBAL, project: PROJECT },
      ],
      [
        "the root of the repository",
        { commit: COMMIT, folder: "" },
        { ...GLOBAL, folder: "" },
      ],
      [
        "a folder into a new project",
        { commit: COMMIT, folder: "config/projects/rig", newProject: true },
        { ...GLOBAL, folder: "config/projects/rig", newProject: true },
      ],
    ])("should plan a restore of %s", async (_, restore, req) => {
      const { client, requests } = answering(PLAN);
      expect(await client.planRestore(restore)).toEqual(PLAN);
      expect(requests).toEqual([["/impact/restore/plan", req]]);
    });

    it("should restore once with the token and the picks of the plan", async () => {
      const done = { ...PLAN, restored: COMMIT };
      const { client, requests, unaryNoRetry } = answering(done);
      const restore = { project: PROJECT, commit: COMMIT };
      const options = { picks: PICKS, holderPicks: [HOLDER] };
      await client.planRestore(restore, options);
      expect(await client.restore(restore, { ...options, token: "5e" })).toEqual(done);
      const req = {
        ...GLOBAL,
        ...restore,
        picks: PICKS,
        holderPicks: { [`schematic:${PROJECT}`]: "delete" },
      };
      expect(requests).toEqual([
        ["/impact/restore/plan", req],
        ["/impact/restore/apply", { ...req, token: "5e" }],
      ]);
      expect(unaryNoRetry.send).toHaveBeenCalledTimes(1);
    });

    it("should refuse two picks for one path before any request", async () => {
      const { client, requests } = answering(PLAN);
      const picks = [...PICKS, ...PICKS];
      const restore = { commit: COMMIT };
      await expect(client.planRestore(restore, { picks })).rejects.toThrow(
        "two picks for the path logs/events.json",
      );
      await expect(client.restore(restore, { picks, token: "5e" })).rejects.toThrow(
        "two picks for the path logs/events.json",
      );
      expect(requests).toEqual([]);
    });

    it.each(NOT_FULL_HASHES)(
      "should refuse %s of a hash before any request",
      async (_, commit) => {
        const { client, requests } = answering(PLAN);
        await expect(client.planRestore({ commit })).rejects.toThrow(
          "must be a full commit hash",
        );
        await expect(client.restore({ commit }, { token: "5e" })).rejects.toThrow(
          "must be a full commit hash",
        );
        expect(requests).toEqual([]);
      },
    );
  });
});
