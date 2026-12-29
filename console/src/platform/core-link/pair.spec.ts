// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer } from "node:http";
import type { AddressInfo } from "node:net";

import {
  type access,
  type link,
  NotFoundError,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  createTestUser,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import type { net } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  afterEach,
  assert,
  beforeAll,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { CoreLink } from "@/platform/core-link";
import {
  createIdleLink,
  deleteMade,
  retrieveMade,
} from "@/platform/core-link/testutil";

// The test Core links to itself, so it is both this Core and the other one.
const here = createTestClient();
const there = createTestClient();

const PLAINTEXT = { type: "plaintext" } as const;
const TLS = { type: "tls", serverTrust: { type: "system_roots" } } as const;

/** Serves a Core of another release, and returns its address. */
const serveOtherRelease = async (): Promise<net.Address> => {
  const server = createServer((req, res) => {
    req.resume();
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ node_version: "0.1.0" }));
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  onTestFinished(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });
  return { host: "127.0.0.1", port: (server.address() as AddressInfo).port };
};

const roleKey = async (name: string): Promise<access.role.Key> => {
  const [role] = await here.access.roles.retrieve({ where: { name: { eq: name } } });
  if (role == null) throw new NotFoundError(`no role named ${name}`);
  return role.key;
};

/**
 * Makes a client that finds no name on its Core. The specs share one Core, and a Core
 * that has a name cannot go without.
 */
const withoutName = async (client: Synnax): Promise<Synnax> => {
  const status = await client.connect();
  assert(status.variant !== "error");
  vi.spyOn(client, "connect").mockResolvedValue({
    ...status,
    details: { ...status.details, coreName: undefined },
  });
  return client;
};

/**
 * Makes a client whose Core gives no status of a link, with a clock that stops when it
 * waits for one.
 */
const withoutStatus = (): Synnax => {
  const client = createTestClient();
  const watch = client.links.watch.bind(client.links);
  vi.spyOn(client.links, "watch").mockImplementation((query) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const live = watch(query);
    vi.spyOn(live, "retrieve").mockReturnValue(new Promise(() => {}));
    vi.spyOn(live, "onChange").mockReturnValue(() => {});
    return live;
  });
  return client;
};

/** Waits until {@link withoutStatus} stops the clock. The steps before are real. */
const waitForFakeTimers = async (): Promise<void> => {
  await vi.waitUntil(() => vi.isFakeTimers(), { timeout: 10_000 });
};

const pair = async (
  overrides: Partial<CoreLink.PairParams> = {},
): Promise<{ name: string; hereName: string; made: Promise<link.Link> }> => {
  const { name = uniqueName("Central"), hereName = uniqueName("Stand") } = overrides;
  onTestFinished(async () => await deleteMade(here, [name, hereName]));
  return {
    name,
    hereName,
    made: CoreLink.pair({
      here,
      there,
      address: testCoreAddress(),
      transport: PLAINTEXT,
      viewable: false,
      ...overrides,
      name,
      hereName,
    }),
  };
};

describe("CoreLink", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await here.core.rename("Core B");
  });

  describe("pair", () => {
    // The cleanup of each spec runs after this, and talks to the Core.
    afterEach(() => {
      vi.useRealTimers();
    });

    it("should connect with a user that has the name of this Core", async () => {
      const { name, hereName, made } = await pair();
      const { key, route } = await made;
      expect(route).toMatchObject({ type: "dial", twoWay: false });
      const { status } = await here.links.retrieve({ key, includeStatus: true });
      expect(status?.variant).toEqual("success");
      const { users, secrets, links } = await retrieveMade(here, [name, hereName]);
      expect(users).toEqual([
        expect.objectContaining({
          name: hereName,
          role: await roleKey(CoreLink.ROLE_THERE),
        }),
      ]);
      expect(secrets.map((s) => s.name)).toEqual([`${name} API key`]);
      expect(links.map((l) => l.name)).toEqual([name]);
    });

    it("should let the other Core view this one", async () => {
      const { name, hereName, made } = await pair({ viewable: true });
      const { route } = await made;
      expect(route).toMatchObject({ type: "dial", twoWay: true });
      const { users, links } = await retrieveMade(here, [name, hereName]);
      const login = users.find((u) => u.name === hereName);
      const guest = users.find((u) => u.name === name);
      expect(guest?.role).toEqual(await roleKey(CoreLink.ROLE_HERE));
      const answer = links.find((l) => l.name === hereName);
      expect(answer?.route).toEqual({ type: "answer", user: login?.key });
    });

    it("should remove all that it made when the Core does not answer", async () => {
      const { name, hereName, made } = await pair({
        address: { host: "127.0.0.1", port: 1 },
        viewable: true,
      });
      await expect(made).rejects.toThrow(name);
      expect(await retrieveMade(here, [name, hereName])).toEqual({
        users: [],
        secrets: [],
        links: [],
      });
    });

    it("should remove all that it made when this Core does not answer", async () => {
      const { name, hereName, made } = await pair({
        here: withoutStatus(),
        viewable: true,
      });
      const refused = expect(made).rejects.toThrow(/^This Core did not answer\.[^:]*$/);
      await waitForFakeTimers();
      await vi.advanceTimersByTimeAsync(20_000);
      vi.useRealTimers();
      await refused;
      expect(await retrieveMade(here, [name, hereName])).toEqual({
        users: [],
        secrets: [],
        links: [],
      });
    });

    it("should name what stays when this Core does not answer a delete", async () => {
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      onTestFinished(() => printError.mockRestore());
      const silent = withoutStatus();
      vi.spyOn(silent.links, "delete").mockReturnValue(new Promise(() => {}));
      const { name, hereName, made } = await pair({ here: silent });
      const refused = expect(made).rejects.toThrow(
        `Delete what is left: the link ${name}, the secret ${name} API key, the user ${hereName}`,
      );
      await waitForFakeTimers();
      await vi.advanceTimersByTimeAsync(40_000);
      await refused;
    });

    it("should name the other Core when it has no name", async () => {
      const nameless = await withoutName(createTestClient());
      onTestFinished(async () => {
        await here.core.rename("Core B");
      });
      const { name, made } = await pair({ there: nameless, viewable: true });
      await made;
      const { details } = await createTestClient().connect();
      expect(details.coreName).toEqual(name);
    });

    it("should say who can help when a person may not name the other Core", async () => {
      const engineer = await withoutName(
        await createTestClientWithRole(here, "Engineer"),
      );
      const { name, hereName, made } = await pair({ there: engineer, viewable: true });
      await expect(made).rejects.toThrow(
        `${name} has no name. Ask a person who manages it to name it in Settings, then connect again.`,
      );
      const { users, secrets, links } = await retrieveMade(here, [name, hereName]);
      expect([...users, ...secrets, ...links]).toEqual([]);
    });

    it("should ask nobody to name a Core that is not to view this one", async () => {
      const nameless = await withoutName(createTestClient());
      const rename = vi.spyOn(nameless.core, "rename");
      const { made } = await pair({ there: nameless });
      await made;
      expect(rename).not.toHaveBeenCalled();
    });

    it("should remove all that it made when this Core refuses the link", async () => {
      const { name, made: first } = await pair();
      const { key } = await first;
      const hereName = uniqueName("Stand");
      const before = await retrieveMade(here, [name, hereName]);
      const { made } = await pair({ name, hereName, viewable: true });
      await expect(made).rejects.toThrow(CoreLink.NameError);
      await expect(made).rejects.toThrow(`a link named ${name} already exists`);
      expect(await retrieveMade(here, [name, hereName])).toEqual(before);
      expect(before.links.map((l) => l.key)).toEqual([key]);
    });

    it.each([
      {
        has: "a user",
        viewable: false,
        create: async (name: string) => {
          await there.users.create({ name, role: await roleKey("Engineer") });
        },
        fix: "Delete it",
      },
      {
        has: "a link",
        viewable: true,
        create: async (name: string) => await createIdleLink(there, name),
        fix: "Delete it",
      },
      {
        has: "a link and a user",
        viewable: true,
        create: async (name: string) => {
          await createIdleLink(there, name);
          await there.users.create({ name, role: await roleKey("Engineer") });
        },
        fix: "Delete them",
      },
    ])(
      "should make nothing when the other Core has $has with the name of this one",
      async ({ has, viewable, create, fix }) => {
        const name = uniqueName("Central");
        const hereName = uniqueName("Stand");
        await create(hereName);
        const before = await retrieveMade(here, [name, hereName]);
        const { made } = await pair({ name, hereName, viewable });
        await expect(made).rejects.toThrow(
          `${name} already has ${has} named ${hereName}. ${fix} on ${name}, or give this Core another name.`,
        );
        expect(await retrieveMade(here, [name, hereName])).toEqual(before);
      },
    );

    it("should name what is in the way on both Cores at once", async () => {
      const name = uniqueName("Central");
      const hereName = uniqueName("Stand");
      const role = await roleKey("Viewer");
      await there.users.create({ name: hereName, role });
      await here.users.create({ name, role });
      const before = await retrieveMade(here, [name, hereName]);
      const { made } = await pair({ name, hereName, viewable: true });
      await expect(made).rejects.toThrow(
        `${name} already has a user named ${hereName}. Delete it on ${name}, or give this Core another name. This Core already has a user named ${name}. Delete it, or give the link another name.`,
      );
      expect(await retrieveMade(here, [name, hereName])).toEqual(before);
    });

    it("should connect beside a user of the name of the link when it needs none here", async () => {
      const name = uniqueName("Central");
      await here.users.create({ name, role: await roleKey("Viewer") });
      const { made } = await pair({ name });
      await expect(made).resolves.toMatchObject({ name });
    });

    it("should connect beside a link of that name when it needs none there", async () => {
      const hereName = uniqueName("Stand");
      await createIdleLink(there, hereName);
      const { name, made } = await pair({ hereName });
      await expect(made).resolves.toMatchObject({ name });
    });

    it("should say who can help when a person may not make users", async () => {
      const engineer = await createTestClientWithRole(here, "Engineer");
      const { name, hereName, made } = await pair({ there: engineer });
      await expect(made).rejects.toThrow(
        `You may not make users on ${name}. Ask an Owner of ${name}`,
      );
      expect((await retrieveMade(here, [name, hereName])).links).toEqual([]);
    });
  });

  describe("dial", () => {
    const createSecret = async (owner: Synnax, value?: string): Promise<string> => {
      const { user: visitor } = await createTestUser(owner, {
        role: await roleKey("Engineer"),
      });
      const { token } = await owner.auth.apiKeys.create({
        name: "Link",
        subject: user.resourceID(visitor.key),
      });
      const { key } = await owner.secrets.create({
        name: uniqueName("API key"),
        source: "stored",
        value: value ?? token,
      });
      return key;
    };

    it("should connect with an API key that a person made", async () => {
      const name = uniqueName("Central");
      onTestFinished(async () => await deleteMade(here, [name]));
      const { key } = await CoreLink.dial({
        here,
        hereName: "Core B",
        name,
        address: testCoreAddress(),
        transport: PLAINTEXT,
        secret: await createSecret(here),
      });
      await expect(here.links.retrieve({ key })).resolves.toMatchObject({ name });
    });

    it.each([
      {
        reason: "the Core refuses the API key",
        address: testCoreAddress,
        transport: PLAINTEXT,
        text: (name: string) =>
          `${name} refused the API key of this link. Give the link a new API key.`,
      },
      {
        reason: "the Core runs another release",
        address: serveOtherRelease,
        transport: PLAINTEXT,
        text: (name: string) => `${name} runs 0.1.0 and this Core runs`,
      },
      {
        reason: "the Core does not use TLS",
        address: testCoreAddress,
        transport: TLS,
        text: (name: string) => `${name} does not use TLS`,
      },
      {
        reason: "no Core answers",
        address: () => ({ host: "127.0.0.1", port: 1 }),
        transport: PLAINTEXT,
        text: (name: string) =>
          `This Core cannot reach ${name} at 127.0.0.1:1. Check the address, and that ${name} is on.`,
      },
    ])(
      "should say why and delete the link when $reason",
      async ({ address, transport, text }) => {
        const name = uniqueName("Central");
        const made = CoreLink.dial({
          here,
          hereName: "Core B",
          name,
          address: await address(),
          transport,
          secret: await createSecret(here, "wrong"),
        });
        await expect(made).rejects.toThrow(text(name));
        const links = await here.links.retrieve({ where: { name: { eq: name } } });
        expect(links).toEqual([]);
      },
    );
  });
});
