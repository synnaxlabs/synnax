// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type access,
  link,
  NotFoundError,
  query,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  createTestUser,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { type net, uuid } from "@synnaxlabs/x";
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

/** Makes a client to which the other Core of each link runs another minor release. */
const withOtherRelease = (): Synnax => {
  const client = createTestClient();
  const watch = client.links.watch.bind(client.links);
  const change = <L extends object>(held: L): L => {
    if (!("status" in held)) return held;
    const { data: status } = link.statusZ.safeParse(held.status);
    if (status?.details.state !== "connected") return held;
    const details = { ...status.details, state: "other_release" };
    return {
      ...held,
      status: { ...status, variant: "warning", message: "Needs an update", details },
    };
  };
  vi.spyOn(client.links, "watch").mockImplementation((params) => {
    const live = watch(params);
    const { retrieve, onChange } = live;
    vi.spyOn(live, "retrieve").mockImplementation(async (...args) =>
      change(await retrieve.apply(live, args)),
    );
    vi.spyOn(live, "onChange").mockImplementation((handler) =>
      onChange.call(live, (changed) =>
        handler(query.isLive(changed) ? change(changed) : changed),
      ),
    );
    return live;
  });
  return client;
};

/** Waits until {@link withoutStatus} stops the clock. The steps before are real. */
const waitForFakeTimers = async (): Promise<void> => {
  await vi.waitUntil(() => vi.isFakeTimers(), { timeout: 10_000 });
};

/** The other name of the host of the test Core, so it is the same Core. */
const sameCore = (): net.Address => {
  const { host, port } = testCoreAddress();
  return { host: host === "localhost" ? "127.0.0.1" : "localhost", port };
};

const NO_CORE: net.Address = { host: "127.0.0.1", port: 1 };

const pair = async (
  overrides: Partial<CoreLink.PairParams> = {},
): Promise<{ name: string; hereName: string; made: Promise<link.Link> }> => {
  const { name = uniqueName("Central"), hereName = uniqueName("Engine") } = overrides;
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
      assert(route.type === "dial");
      expect(route.user).toBeUndefined();
      const { status } = await here.links.retrieve({ key, includeStatus: true });
      expect(status?.variant).toEqual("success");
      const { users, secrets, links } = await retrieveMade(here, [name, hereName]);
      expect(users).toEqual([
        expect.objectContaining({
          name: hereName,
          role: CoreLink.ROLE_THERE.key,
        }),
      ]);
      expect(secrets.map((s) => s.name)).toEqual([`${name} API key`]);
      expect(links.map((l) => l.name)).toEqual([name]);
    });

    it.each([CoreLink.ROLE_THERE, CoreLink.ROLE_HERE])(
      "should know the built-in role $name by its key",
      async ({ key, name }) => {
        await expect(here.access.roles.retrieve({ key })).resolves.toMatchObject({
          name,
          internal: true,
        });
      },
    );

    it("should not take the role of a person with the same name", async () => {
      const { key } = await here.access.roles.create({
        name: CoreLink.ROLE_THERE.name,
      });
      const { name, hereName, made } = await pair();
      await made;
      const { users } = await retrieveMade(here, [name, hereName]);
      await here.access.roles.delete(key).catch(console.error);
      expect(users.map(({ role }) => role)).toEqual([CoreLink.ROLE_THERE.key]);
    });

    it("should keep a link to a Core of another minor release", async () => {
      const { name, hereName, made } = await pair({ here: withOtherRelease() });
      const { key } = await made;
      const { links } = await retrieveMade(here, [name, hereName]);
      expect(links.map((l) => l.key)).toEqual([key]);
    });

    it("should let the other Core view this one", async () => {
      const { name, hereName, made } = await pair({ viewable: true });
      const { route } = await made;
      const { users, links } = await retrieveMade(here, [name, hereName]);
      const login = users.find((u) => u.name === hereName);
      const guest = users.find((u) => u.name === name);
      expect(guest?.role).toEqual(CoreLink.ROLE_HERE.key);
      expect(route).toMatchObject({ type: "dial", user: guest?.key });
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
        `${name} has no name. Ask a person who manages it to name it in Settings, then try again.`,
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
      const hereName = uniqueName("Engine");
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
        const hereName = uniqueName("Engine");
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
      const hereName = uniqueName("Engine");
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
      const hereName = uniqueName("Engine");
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
          address: address(),
          transport,
          secret: await createSecret(here, "wrong"),
        });
        await expect(made).rejects.toThrow(text(name));
        const links = await here.links.retrieve({ where: { name: { eq: name } } });
        expect(links).toEqual([]);
      },
    );
  });

  describe("reroute", () => {
    const connect = async (): Promise<link.Link> => {
      const { made } = await pair();
      const { key } = await made;
      return await here.links.retrieve({ key, includeStatus: true });
    };

    const retrieve = async (key: link.Key): Promise<link.Link> =>
      await createTestClient().links.retrieve({ key, includeStatus: true });

    it("should connect at the new address with the same API key", async () => {
      const { key, secret } = await connect();
      const address = sameCore();
      await CoreLink.reroute({ here, key, address, transport: PLAINTEXT });
      await expect(retrieve(key)).resolves.toMatchObject({
        route: { address },
        secret,
        status: { details: { state: "connected" } },
      });
    });

    it("should put the old address back when no Core answers", async () => {
      const { key, name, route } = await connect();
      await expect(
        CoreLink.reroute({ here, key, address: NO_CORE, transport: PLAINTEXT }),
      ).rejects.toThrow(`This Core cannot reach ${name} at 127.0.0.1:1.`);
      expect((await retrieve(key)).route).toEqual(route);
      await vi.waitUntil(
        async () => (await retrieve(key)).status?.details.state === "connected",
        { timeout: 10_000 },
      );
    });

    it("should not count a status from before the change", async () => {
      const { key, status } = await connect();
      const client = createTestClient();
      const watch = client.links.watch.bind(client.links);
      vi.spyOn(client.links, "watch").mockImplementation((query) => {
        const live = watch(query);
        const { retrieve } = live;
        vi.spyOn(live, "retrieve").mockImplementation(async (...args) => ({
          ...(await retrieve.apply(live, args)),
          status,
        }));
        return live;
      });
      await expect(
        CoreLink.reroute({ here: client, key, address: NO_CORE, transport: PLAINTEXT }),
      ).rejects.toThrow("cannot reach");
    });

    /** Makes a client to which the link of the key led to another Core before. */
    const withOtherCore = async (key: link.Key): Promise<Synnax> => {
      const held = await retrieve(key);
      const { status } = held;
      assert(status != null);
      const client = createTestClient();
      const details = { ...status.details, cluster: uuid.create() };
      vi.spyOn(client.links, "retrieve").mockResolvedValueOnce({
        ...held,
        status: { ...status, details },
      } as never);
      return client;
    };

    it.each([
      { reason: "does not let the link in", letsIn: false },
      { reason: "lets the link in", letsIn: true },
    ])("should refuse another Core that $reason", async ({ letsIn }) => {
      const { hereName, made } = await pair();
      const { key, route } = await made;
      const client = await withOtherCore(key);
      if (!letsIn) {
        const [login] = (await retrieveMade(here, [hereName])).users;
        const keys = await here.auth.apiKeys.retrieve([user.resourceID(login.key)]);
        await here.auth.apiKeys.delete(...keys.map(({ key }) => key));
      }
      await expect(
        CoreLink.reroute({
          here: client,
          key,
          address: sameCore(),
          transport: PLAINTEXT,
        }),
      ).rejects.toThrow("This is another Core. Link it as a new one.");
      expect((await retrieve(key)).route).toEqual(route);
    });

    it("should take any Core for a link that never connected", async () => {
      const { key } = await connect();
      const { name, secret } = await retrieve(key);
      await here.links.delete(key);
      const idle = await here.links.create({
        name,
        route: { type: "dial", address: NO_CORE, transport: PLAINTEXT },
        secret,
      });
      await CoreLink.reroute({
        here,
        key: idle.key,
        address: testCoreAddress(),
        transport: PLAINTEXT,
      });
      expect((await retrieve(idle.key)).status?.details.state).toBe("connected");
    });

    it("should say that the new address stays when it cannot go back", async () => {
      const { key } = await connect();
      const logged = vi.spyOn(console, "error").mockImplementation(() => {});
      const client = createTestClient();
      const dispatch = client.links.dispatch.bind(client.links);
      vi.spyOn(client.links, "dispatch")
        .mockImplementationOnce(dispatch)
        .mockRejectedValueOnce(new Error("no answer"));
      await expect(
        CoreLink.reroute({ here: client, key, address: NO_CORE, transport: PLAINTEXT }),
      ).rejects.toThrow("The link keeps the new address.");
      expect(logged).toHaveBeenCalledOnce();
      logged.mockRestore();
    });
  });
});
