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
import { LinkDownError, NotFoundError, PathError } from "@/index";
import type { link } from "@/link";
import { replication } from "@/replication";
import type { resource } from "@/resource";
import {
  createTestClient,
  createTestUser,
  testClientParams,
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

  /** What a policy of the other Core asks for. */
  type Order = Partial<
    Pick<replication.PreviewInput, "everything" | "targets" | "except">
  > & {
    samples?: replication.ReducedSamples;
  };

  /** Makes a link that a new user opens, and sends orders as the Core of that user. */
  const createSender = async () => {
    const roles = await client.access.roles.retrieve({});
    const role = roles.find(({ name }) => name === "Owner");
    if (role == null) throw new NotFoundError("the Core has no role Owner");
    const { user, username, password } = await createTestUser(client, {
      role: role.key,
    });
    const caller = createTestClient({ username, password, sessionPersistent: true });
    await caller.auth.sessions.retrieve();
    const { key: link } = await client.links.create({
      name: uniqueName("Core A"),
      route: { type: "answer", user: user.key },
      secret,
    });
    const { host, port } = testClientParams();
    /** Sends the order of a policy, and returns the rule that it made. */
    const take = async (
      order: Order,
      saved: number = 1,
      policy: replication.PolicyKey = uuid.create(),
    ): Promise<replication.Rule> => {
      const res = await fetch(`http://${host}:${port}/api/v1/link/replication/take`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${caller.auth.token}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          core: client.connection.status.details.clusterKey,
          orders: [{ policy, saved, rule: { samples: { type: "all" }, ...order } }],
        }),
      });
      await expect(res.json()).resolves.toMatchObject({
        answers: expect.arrayContaining([
          expect.objectContaining({
            policy,
            result: expect.objectContaining({ type: "follows" }),
          }),
        ]),
      });
      const reader = createTestClient();
      const rules = await reader.replication.rules.retrieve({ links: link });
      const rule = rules.find((r) => r.policy === policy);
      if (rule == null) throw new NotFoundError("the policy has no rule");
      return rule;
    };
    return { link, take };
  };

  describe("rules", () => {
    it("should retrieve the rules of a link", async () => {
      const { link, take } = await createSender();
      const target = await createFolder();
      const whole = await take({ everything: true });
      const rule = await take({ targets: [target] });
      expect(rule).toMatchObject({
        link,
        everything: false,
        targets: [target],
        except: [],
        samples: { type: "all" },
      });
      const { rules } = client.replication;
      await expect(rules.retrieve(rule.key)).resolves.toEqual(rule);
      await expect(rules.retrieve({ links: link, targets: target })).resolves.toEqual([
        rule,
      ]);
      await expect(rules.retrieve({ links: link, everything: true })).resolves.toEqual([
        whole,
      ]);
    });

    it("should list a new rule, and then its change", async () => {
      const { link, take } = await createSender();
      const target = await createFolder();
      const part = await createFolder(target);
      const reader = createTestClient();
      const list = reader.replication.rules.watch({ links: link });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await waitForStreamLive(reader.connection);
      const first = await take({ targets: [target] });
      await expect.poll(() => list.getCached()?.records).toEqual([first]);
      const samples = { type: "reduced", rate: 10, aggregation: "average" } as const;
      const second = await take(
        { targets: [target], except: [part], samples },
        2,
        first.policy,
      );
      expect(second).toMatchObject({
        key: first.key,
        except: [part],
        samples: { ...samples, rate: new Rate(10) },
      });
      await expect.poll(() => list.getCached()?.records).toEqual([second]);
    });

    it("should list a rule once its policy makes it copy everything", async () => {
      const { link, take } = await createSender();
      const reader = createTestClient();
      const list = reader.replication.rules.watch({ links: link, everything: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await waitForStreamLive(reader.connection);
      const { policy } = await take({ targets: [await createFolder()] });
      expect(list.getCached()?.records).toEqual([]);
      const rule = await take({ everything: true }, 2, policy);
      await expect.poll(() => list.getCached()?.records).toEqual([rule]);
    });

    it("should delete a rule", async () => {
      const { take } = await createSender();
      const { key } = await take({ everything: true });
      await client.replication.rules.delete(key);
      await expect(client.replication.rules.retrieve(key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("preview and applied", () => {
    it("should tell what a rule would do, and what the rules do", async () => {
      const { link, take } = await createSender();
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
      const { key, policy } = await take({
        targets: [folder],
        except: [channel.resourceID(ch.key)],
      });
      await expect(outcomeOf()).resolves.toEqual({ type: "left_out", rule: key });
      await take({ targets: [folder] }, 2, policy);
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
    ])("should refuse a %s that does not exist", async (path, make) => {
      const rule = await make();
      const refusal = { path: expect.arrayContaining([path]) };
      await expect(client.replication.preview(rule)).rejects.toMatchObject(refusal);
    });

    it("should preview a saved rule of the whole Core", async () => {
      const { take } = await createSender();
      const rule = await take({ everything: true });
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
    });

    it("should preview a change of a saved rule to other targets", async () => {
      const [first, second] = [await createFolder(), await createFolder()];
      const { take } = await createSender();
      const rule = await take({ targets: [first] });
      await client.channels.create({
        name: uniqueName("replicated"),
        dataType: "float32",
        group: second.key,
      });
      const { link, policy } = rule;
      const preview = await client.replication.preview({
        link,
        policy,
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
        client.replication.readBack(
          link,
          new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2)),
        ),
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
