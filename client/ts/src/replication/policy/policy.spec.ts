// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Rate, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { AccessDeniedError, NotFoundError, PathError } from "@/index";
import { replication } from "@/replication";
import {
  createTestClient,
  createTestClientWithPolicy,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const { policies } = client.replication;

// No link leads to the Cores, and this Core does not check that they have the folders.
const createSource = (): replication.policy.Source => ({
  core: uuid.create(),
  everything: false,
  targets: [group.resourceID(uuid.create())],
  except: [],
});

describe("replication.policies", () => {
  it("should create a policy, and retrieve it", async () => {
    const source = createSource();
    const policy = await policies.create({
      cores: [{ core: source.core, targets: source.targets }],
    });
    expect(policy).toMatchObject({
      every: false,
      cores: [source],
      samples: { type: "all" },
    });
    expect(policy.saved.valueOf()).toBeGreaterThan(0n);
    const reader = createTestClient();
    await expect(
      reader.replication.policies.retrieve({ key: policy.key }),
    ).resolves.toEqual(policy);
  });

  it("should create a list of policies", async () => {
    const sources = [createSource(), createSource()];
    const made = await policies.create(sources.map((s) => ({ cores: [s] })));
    expect(made.map(({ cores }) => cores)).toEqual(sources.map((s) => [s]));
  });

  it("should copy every Core, in one policy at most", async () => {
    const policy = await policies.create({ every: true });
    onTestFinished(async () => await policies.delete(policy.key));
    expect(policy).toMatchObject({ every: true, cores: [] });
    await expect(policies.create({ every: true })).rejects.toMatchObject({
      path: expect.arrayContaining(["every"]),
    });
  });

  it("should refuse a policy that names nothing to copy", async () => {
    await expect(policies.create({})).rejects.toSatisfy(PathError.matches);
    await expect(
      policies.create({ cores: [{ core: uuid.create() }] }),
    ).rejects.toMatchObject({ path: expect.arrayContaining(["targets"]) });
  });

  it("should refuse a second policy for a part of a Core", async () => {
    const source = createSource();
    await policies.create({ cores: [source] });
    await expect(policies.create({ cores: [source] })).rejects.toSatisfy(
      PathError.matches,
    );
  });

  it("should send a new policy and its edit to another client", async () => {
    const other = createTestClient();
    await other.replication.policies.retrieve({});
    await waitForStreamLive(other.connection);
    const source = createSource();
    const { key, saved } = await policies.create({ cores: [source] });
    const cached = async () => await other.replication.policies.retrieve({ key });
    await expect.poll(cached).toMatchObject({ cores: [source] });
    const samples = { type: "reduced", rate: 10, aggregation: "average" } as const;
    await policies.dispatch(
      key,
      replication.policy.set({ path: ["samples"], value: samples }),
    );
    await expect.poll(cached).toMatchObject({
      cores: [source],
      samples: { ...samples, rate: new Rate(10) },
    });
    const edited = await cached();
    expect(edited.saved.valueOf()).toBeGreaterThan(saved.valueOf());
    await expect
      .poll(async () => (await policies.retrieve({ key })).saved)
      .toEqual(edited.saved);
  });

  it("should delete a policy", async () => {
    const { key } = await policies.create({ cores: [createSource()] });
    await policies.delete(key);
    await expect(policies.retrieve({ key })).rejects.toThrow(NotFoundError);
  });

  it("should refuse a caller who may not read every sample", async () => {
    const caller = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [
        replication.policy.TYPE_RESOURCE_ID,
        replication.TYPE_RESOURCE_ID,
        { type: "core_link", key: "" },
      ],
      actions: ["create", "retrieve", "update"],
    });
    await expect(
      caller.replication.policies.create({ cores: [createSource()] }),
    ).rejects.toSatisfy(AccessDeniedError.matches);
  });
});
