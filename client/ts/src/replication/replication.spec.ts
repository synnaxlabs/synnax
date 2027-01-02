// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Rate, TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { group } from "@/group";
import { AccessDeniedError, LinkDownError, NotFoundError, PathError } from "@/index";
import type { link } from "@/link";
import { replication } from "@/replication";
import type { resource } from "@/resource";
import {
  createTestClient,
  createTestClientWithPolicy,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const createFolder = async (parent?: resource.ID): Promise<resource.ID> => {
  const { key } = await client.groups.create({
    name: uniqueName("replication"),
    scope: "channel",
    parent,
  });
  return group.resourceID(key);
};

describe("replication", () => {
  let secret: string;
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    ({ key: secret } = await client.secrets.create({
      name: uniqueName("Core A API key"),
      source: "stored",
      value: "key",
    }));
  });
  // Nothing answers at the address, so no rule of the link copies anything.
  const createLink = async (): Promise<link.Key> => {
    const { key } = await client.links.create({
      name: uniqueName("Core A"),
      route: { type: "dial", address: { host: "core-a.example.com" } },
      secret,
    });
    return key;
  };

  describe("rules", () => {
    it("should create a rule that copies every sample, and retrieve it", async () => {
      const link = await createLink();
      const target = await createFolder();
      const rule = await client.replication.rules.create({ link, targets: [target] });
      expect(rule).toMatchObject({
        link,
        everything: false,
        targets: [target],
        except: [],
        samples: { type: "all" },
      });
      await expect(client.replication.rules.retrieve(rule.key)).resolves.toEqual(rule);
      await expect(
        client.replication.rules.retrieve({ links: link, targets: target }),
      ).resolves.toEqual([rule]);
      await expect(
        client.replication.rules.retrieve({ links: link, everything: true }),
      ).resolves.toEqual([]);
    });

    it("should create a rule for the whole Core", async () => {
      const link = await createLink();
      const rule = await client.replication.rules.create({ link, everything: true });
      expect(rule).toMatchObject({ everything: true, targets: [] });
      await expect(
        client.replication.rules.retrieve({ links: link, everything: true }),
      ).resolves.toEqual([rule]);
    });

    it("should refuse a second rule of a link for a target", async () => {
      const link = await createLink();
      const target = await createFolder();
      await client.replication.rules.create({ link, targets: [target] });
      await expect(
        client.replication.rules.create({ link, targets: [target] }),
      ).rejects.toSatisfy(PathError.matches);
    });

    it("should refuse a caller who may not read samples", async () => {
      const link = await createLink();
      const target = await createFolder();
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [
          replication.TYPE_RESOURCE_ID,
          group.TYPE_RESOURCE_ID,
          { type: "core_link", key: "" },
        ],
        actions: ["create", "retrieve", "update"],
      });
      await expect(
        userClient.replication.rules.create({ link, targets: [target] }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should send an edit to the Core and to another client", async () => {
      const link = await createLink();
      const target = await createFolder();
      const part = await createFolder(target);
      const { key } = await client.replication.rules.create({
        link,
        targets: [target],
      });
      const other = createTestClient();
      await other.replication.rules.retrieve(key);
      await waitForStreamLive(other.connection);
      const samples = { type: "reduced", rate: 10, aggregation: "average" } as const;
      await client.replication.rules.dispatch(key, [
        replication.set({ path: ["except"], value: [part] }),
        replication.set({ path: ["samples"], value: samples }),
      ]);
      await expect
        .poll(async () => await other.replication.rules.retrieve(key))
        .toMatchObject({ except: [part], samples: { ...samples, rate: new Rate(10) } });
    });

    it("should change what a rule copies", async () => {
      const [first, second] = [await createFolder(), await createFolder()];
      const { key } = await client.replication.rules.create({
        link: await createLink(),
        targets: [first],
      });
      const change = async (path: string, value: unknown) => {
        await client.replication.rules.dispatch(
          key,
          replication.set({ path: [path], value }),
        );
        return await client.replication.rules.retrieve(key);
      };
      await expect(change("targets", [first, second])).resolves.toMatchObject({
        everything: false,
        targets: [first, second],
      });
      await expect(change("everything", true)).resolves.toMatchObject({
        everything: true,
        targets: [first, second],
      });
    });

    it("should list a rule once another client makes it copy everything", async () => {
      const link = await createLink();
      const { key } = await client.replication.rules.create({
        link,
        targets: [await createFolder()],
      });
      const other = createTestClient();
      // Opening the stream makes each list fetch again, so it comes before the list.
      await other.replication.rules.retrieve({ links: await createLink() });
      await waitForStreamLive(other.connection);
      const params = { links: link, everything: true };
      const list = other.replication.rules.watch(params);
      onTestFinished(list.onChange(() => {}));
      expect((await list.retrieve()).records).toEqual([]);
      await client.replication.rules.dispatch(
        key,
        replication.set({ path: ["everything"], value: true }),
      );
      await expect.poll(() => list.getCached()?.records).toMatchObject([{ key }]);
    });

    it("should delete a rule", async () => {
      const link = await createLink();
      const { key } = await client.replication.rules.create({ link, everything: true });
      await client.replication.rules.delete(key);
      await expect(client.replication.rules.retrieve(key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("preview and applied", () => {
    it("should tell what a rule would do, and what the rules do", async () => {
      const link = await createLink();
      const folder = await createFolder();
      const ch = await client.channels.create({
        name: uniqueName("replicated"),
        dataType: "float32",
        group: folder.key,
      });
      const preview = await client.replication.preview({ link, targets: [folder] });
      expect(preview.changes).toEqual([{ channels: 1 }]);
      expect(preview.stopped).toEqual(0);
      expect(preview.oldest).toBeUndefined();
      const outcomeOf = async (): Promise<replication.Outcome | undefined> =>
        (await client.replication.applied(ch.key)).find((a) => a.link === link)
          ?.outcome;
      await expect(outcomeOf()).resolves.toEqual({ type: "uncovered" });
      const { key } = await client.replication.rules.create({
        link,
        targets: [folder],
        except: [channel.resourceID(ch.key)],
      });
      await expect(outcomeOf()).resolves.toEqual({ type: "left_out", rule: key });
      await client.replication.rules.dispatch(
        key,
        replication.set({ path: ["except"], value: [] }),
      );
      await expect(outcomeOf()).resolves.toEqual({ type: "copied", rule: key });
    });

    it.each([
      ["link", async () => ({ link: uuid.create(), everything: true })],
      [
        "targets",
        async () => ({
          link: await createLink(),
          targets: [group.resourceID(uuid.create())],
        }),
      ],
    ])("should refuse a %s that does not exist, as a save does", async (path, make) => {
      const rule = await make();
      const refusal = { path: expect.arrayContaining([path]) };
      await expect(client.replication.preview(rule)).rejects.toMatchObject(refusal);
      await expect(client.replication.rules.create(rule)).rejects.toMatchObject(
        refusal,
      );
    });

    it("should preview a saved rule of the whole Core", async () => {
      const rule = await client.replication.rules.create({
        link: await createLink(),
        everything: true,
      });
      await client.channels.create({
        name: uniqueName("replicated"),
        dataType: "float32",
      });
      expect(rule).toMatchObject({ everything: true, targets: [] });
      const { changes } = await client.replication.preview(rule);
      // Other specs create channels too, so how many it copies is not known.
      expect(changes.map(({ rule }) => rule)).toEqual([rule.key]);
    });

    it("should refuse a rule that names nothing to copy", async () => {
      const rule = { link: await createLink() };
      const refusal = { path: ["targets"] };
      await expect(client.replication.preview(rule)).rejects.toMatchObject(refusal);
      await expect(client.replication.rules.create(rule)).rejects.toMatchObject(
        refusal,
      );
    });

    it("should preview a change of a saved rule to other targets", async () => {
      const [first, second] = [await createFolder(), await createFolder()];
      const rule = await client.replication.rules.create({
        link: await createLink(),
        targets: [first],
      });
      await client.channels.create({
        name: uniqueName("replicated"),
        dataType: "float32",
        group: second.key,
      });
      const preview = await client.replication.preview({
        ...rule,
        targets: [first, second],
      });
      expect(preview.changes).toEqual([{ channels: 1 }]);
      expect(preview.lastHour.valueOf()).toEqual(0);
    });
  });

  describe("destinations", () => {
    it("should give the defaults, and then what was set", async () => {
      const link = await createLink();
      await expect(
        client.replication.retrieveDestinations({ links: [link] }),
      ).resolves.toEqual([replication.destinationZ.parse({ link })]);
      const from = TimeStamp.seconds(5);
      await client.replication.setDestination({ link, from, keepDeleted: true });
      await expect(
        client.replication.retrieveDestinations({ links: [link] }),
      ).resolves.toEqual([{ link, from, keepDeleted: true, projects: [] }]);
    });

    it("should leave a live search alone when one is set", async () => {
      const link = await createLink();
      const errors: Error[] = [];
      const reader = createTestClient({ onInternalError: (err) => errors.push(err) });
      const name = uniqueName("after_destination");
      const list = reader.resources.watch({ searchTerm: name, types: ["label"] });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await waitForStreamLive(reader.connection);
      await client.replication.setDestination({ link, keepDeleted: true });
      // The label comes over the same stream, after the destination.
      await client.labels.create({
        name,
        color: { type: "fixed", value: "#E774D0" },
      });
      await expect
        .poll(() => list.getCached()?.records.map((r) => r.name))
        .toEqual([name]);
      expect(errors).toEqual([]);
    });

    it("should find no link to a Core that none leads to", async () => {
      await createLink();
      await expect(
        client.replication.retrieveDestinations({ cluster: uuid.create() }),
      ).resolves.toEqual([]);
    });

    it("should refuse two entries for the same project", async () => {
      const link = await createLink();
      await expect(
        client.replication.setDestination({
          link,
          projects: [{ there: uuid.create() }, { there: uuid.create() }],
        }),
      ).rejects.toThrow(PathError);
    });
  });

  describe("copyAgain and readBack", () => {
    it("should fail while the other Core never answered", async () => {
      const link = await createLink();
      await expect(client.replication.copyAgain(link)).rejects.toThrow(LinkDownError);
      await expect(
        client.replication.readBack(link, {
          timeRange: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2)),
          incomplete: true,
        }),
      ).rejects.toThrow(LinkDownError);
      await expect(client.replication.readBack(link)).rejects.toThrow(LinkDownError);
    });

    it("should stop no read-back without an error", async () => {
      await expect(
        client.replication.stopReadBack(await createLink()),
      ).resolves.toBeUndefined();
    });
  });
});
