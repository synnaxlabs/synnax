// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError, UploadRejectedError } from "@/index";
import { createTestClient, newStoredChannel } from "@/testutil";

const client = createTestClient();

describe("sift.upload", async () => {
  const apiKey = await client.secrets.create({
    name: `Sift API key ${id.create()}`,
    source: "stored",
    value: "sift-key",
  });
  const createEnvironment = async (rack: number) =>
    await client.sift.environments.create({
      rack,
      name: id.create(),
      address: { host: "localhost", port: 1 },
      transport: { type: "plaintext" },
      apiKey: apiKey.key,
    });
  // The Core runs the Sift scan task on its embedded rack.
  const [embedded] = await client.racks.retrieve({
    where: { embedded: { eq: true }, integrations: { any: ["sift"] } },
  });
  const env = await createEnvironment(embedded.key);
  const data = await newStoredChannel(client);

  it("should return the key of the status that reports a range upload", async () => {
    const end = TimeStamp.now().sub(TimeSpan.SECOND);
    const rng = await client.ranges.create({
      name: id.create(),
      timeRange: new TimeRange(end.sub(TimeSpan.SECOND), end),
    });
    const key = await client.sift.upload(env, {
      asset: "Stand 1",
      channels: [data.key],
      rangeKey: rng.key,
    });
    const stat = await client.statuses.retrieve({ key });
    expect(stat.name).toBe(rng.name);
    await client.statuses.delete(key);
  });

  it("should reject an upload that names no data", async () => {
    await expect(
      client.sift.upload(env, { asset: "Stand 1", channels: [data.key] }),
    ).rejects.toThrow(UploadRejectedError);
  });

  it("should send the time range, which the Core rejects in the future", async () => {
    const start = TimeStamp.now().add(TimeSpan.HOUR);
    const err = await client.sift
      .upload(env, {
        asset: "Stand 1",
        channels: [data.key],
        timeRange: new TimeRange(start, start.add(TimeSpan.SECOND)),
      })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(UploadRejectedError);
    const rejected = err as UploadRejectedError;
    // The scan task puts the reason in the description of its reply.
    expect(rejected.message).toMatch(
      /^Failed to upload to Sift: .*starts in the future/,
    );
    expect(rejected.toStatus()).toEqual({
      message: "Failed to upload to Sift",
      description: expect.stringContaining("starts in the future"),
    });
  });

  it("should keep a rejection matchable across an encode and decode", async () => {
    const err = await client.sift
      .upload(env, { asset: "Stand 1", channels: [data.key] })
      .catch((e: unknown) => e);
    const decoded = errors.decode(errors.encode(err));
    expect(UploadRejectedError.matches(decoded)).toBe(true);
    expect(decoded).toHaveProperty("message", (err as UploadRejectedError).message);
    expect((decoded as UploadRejectedError).toStatus()).toEqual(
      (err as UploadRejectedError).toStatus(),
    );
  });

  it("should throw when the rack of the environment runs no scan task", async () => {
    const rack = await client.racks.create({
      name: id.create(),
      integrations: ["sift"],
    });
    const other = await createEnvironment(rack.key);
    await expect(
      client.sift.upload(other, {
        asset: "Stand 1",
        channels: [data.key],
        timeRange: new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(1)),
      }),
    ).rejects.toThrow(NotFoundError);
  });
});
