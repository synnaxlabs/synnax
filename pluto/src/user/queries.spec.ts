// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type access, user } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestUser,
  TEST_CREDENTIALS,
  TEST_PICTURE,
  TEST_USER_PASSWORD,
} from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeAll, describe, expect, it } from "vitest";

import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderHookSuspended,
} from "@/testutil";
import { User } from "@/user";

const path = User.formPath;

describe("User queries", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  let role: access.role.Role;

  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    role = await createEmptyRole(client);
  });

  describe("useResultMultiple", () => {
    it("should follow the users that exist and leave out the rest", async () => {
      const [ada, grace] = await client.users.create([
        { name: "Ada", role: role.key },
        { name: "Grace", role: role.key },
      ]);
      const keys = [ada.key, uuid.create(), grace.key];
      const { result } = renderHook(() => User.useResultMultiple({ keys }), {
        wrapper,
      });
      const names = () => result.current.data?.map(({ name }) => name).sort();
      await waitFor(() => expect(names()).toEqual(["Ada", "Grace"]));
      await client.users.rename(ada.key, "Ada Lovelace");
      await waitFor(() => expect(names()).toEqual(["Ada Lovelace", "Grace"]));
    });
  });

  describe("avatars", () => {
    const createUser = async () =>
      await client.users.create({ name: "Test User", role: role.key });

    it("should show a picture once it is set, and none once it is removed or reset", async () => {
      const { key } = await createUser();
      const { result } = renderHook(
        () => ({
          image: User.useAvatarImage({ key }),
          source: User.useAvatarSource({ key }),
          set: User.useSetAvatar(),
          remove: User.useRemoveAvatar(),
          reset: User.useResetAvatar(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.image.variant).toEqual("success"));
      expect(result.current.image.data).toBeNull();
      expect(result.current.source.data).toBeNull();
      await act(async () => {
        await result.current.set.updateAsync({ key, image: TEST_PICTURE });
      });
      await waitFor(() =>
        expect(result.current.image.data).toMatch(/^data:image\/jpeg;base64,\/9j\//),
      );
      expect(result.current.source.data).toEqual("uploaded");
      await act(async () => {
        await result.current.remove.updateAsync(key);
      });
      await waitFor(() => expect(result.current.image.data).toBeNull());
      expect(result.current.source.data).toEqual("removed");
      const [stored] = await client.avatars.retrieve({ users: [key] });
      expect(stored.source).toEqual("removed");
      await act(async () => {
        await result.current.reset.updateAsync(key);
      });
      await waitFor(() => expect(result.current.source.data).toBeNull());
      expect(await client.avatars.retrieve({ users: [key] })).toEqual([]);
    });
  });

  describe("useDelete", () => {
    it("should delete a single user", async () => {
      const testUser = await client.users.create({
        name: "Test User",
        role: role.key,
      });

      const { result } = renderHook(() => User.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync(testUser.key);
      });

      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
      });

      await expect(client.users.retrieve(testUser.key)).rejects.toThrow();
    });

    it("should delete multiple users", async () => {
      const user1 = await client.users.create({
        name: "User One",
        role: role.key,
      });
      const user2 = await client.users.create({
        name: "User Two",
        role: role.key,
      });

      const { result } = renderHook(() => User.useDelete(), { wrapper });

      await act(async () => {
        await result.current.updateAsync([user1.key, user2.key]);
      });

      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
      });

      await expect(client.users.retrieve(user1.key)).rejects.toThrow();
      await expect(client.users.retrieve(user2.key)).rejects.toThrow();
    });
  });

  describe("useSetRole", () => {
    it("should change a user's role", async () => {
      const to = await createEmptyRole(client);
      const testUser = await client.users.create({
        name: "Test User",
        role: role.key,
      });
      const { result } = renderHook(() => User.useSetRole(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: testUser.key, role: to.key });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.users.retrieve(testUser.key)).role).toEqual(to.key);
    });

    it("should report an error when the Core refuses the change", async () => {
      const [p] = await client.auth.passwords.retrieve({
        usernames: [TEST_CREDENTIALS.username],
      });
      const root = await client.users.retrieve(p.subject.key);
      const { result } = renderHook(() => User.useSetRole(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: root.key, role: role.key });
      });
      expect(result.current.variant).toEqual("error");
      expect(result.current.status.description).toEqual(
        `Cannot change the role of root user ${root.name}`,
      );
      expect((await client.users.retrieve(root.key)).role).not.toEqual(role.key);
    });
  });

  describe("useSetDisabled", () => {
    it("should disable a user and enable them again", async () => {
      const { key } = await client.users.create({ name: "Test User", role: role.key });
      const { result } = renderHook(() => User.useSetDisabled(), { wrapper });
      for (const disabled of [true, false]) {
        await act(async () => {
          await result.current.updateAsync({ key, disabled });
        });
        expect(result.current.variant).toEqual("success");
        expect((await client.users.retrieve(key)).disabled).toBe(disabled);
      }
    });
  });

  describe("useRename", () => {
    it("should change a user's name", async () => {
      const testUser = await client.users.create({
        name: "Test User",
        role: role.key,
      });

      const { result } = renderHook(() => User.useRename(), { wrapper });

      await act(async () => {
        await result.current.updateAsync({ key: testUser.key, name: "Renamed User" });
      });

      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
      });

      const retrieved = await client.users.retrieve(testUser.key);
      expect(retrieved.name).toBe("Renamed User");
    });

    it("should hold the new name in the cache once the rename resolves", async () => {
      const testUser = await client.users.create({
        name: "Test User",
        role: role.key,
      });
      const { result } = renderHook(() => User.useRename(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: testUser.key, name: "Renamed User" });
      });
      expect(client.users.watch(testUser.key).getCached()).toMatchObject({
        name: "Renamed User",
      });
    });
  });

  describe("use", () => {
    it("should retrieve a user by key", async () => {
      const testUser = await client.users.create({
        name: "Retrieve Test",
        role: role.key,
      });

      const { result } = await renderHookSuspended(
        () => User.use({ key: testUser.key }),
        {
          wrapper,
        },
      );

      await waitFor(() => {
        expect(result.current).not.toBeNull();
      });

      expect(result.current?.key).toEqual(testUser.key);
      expect(result.current?.name).toEqual(testUser.name);
    });

    it("should retrieve the current authenticated user when no key provided", async () => {
      const { result } = await renderHookSuspended(() => User.use({}), {
        wrapper,
      });

      await waitFor(() => {
        expect(result.current).not.toBeNull();
      });

      expect(result.current).not.toBeNull();
      const { username } = TEST_CREDENTIALS;
      const [p] = await client.auth.passwords.retrieve({ usernames: [username] });
      expect(result.current?.key).toEqual(p.subject.key);
    });

    it("should update the current user on a rename from another client", async () => {
      const roles = await client.access.roles.retrieve({});
      const viewer = roles.find((r) => r.name === "Viewer");
      assert(viewer != null);
      const { user: u, username } = await createTestUser(client, { role: viewer.key });
      const userClient = createTestClient({ username, password: TEST_USER_PASSWORD });
      const { result } = renderHook(() => User.useResult({}), {
        wrapper: createSynnaxWrapper({ client: userClient }),
      });
      // Changes made while the stream is still opening are lost, so open it first.
      await userClient.connect();
      await waitFor(() => expect(result.current.data?.key).toEqual(u.key));
      await client.users.rename(u.key, "Abigail Adams");
      await waitFor(() => expect(result.current.data?.name).toEqual("Abigail Adams"));
    });

    it("should cache retrieved users", async () => {
      const testUser = await client.users.create({
        name: "Cached User",
        role: role.key,
      });

      const { result: result1 } = await renderHookSuspended(
        () => User.use({ key: testUser.key }),
        { wrapper },
      );
      await waitFor(() => expect(result1.current).not.toBeNull());

      const { result: result2 } = await renderHookSuspended(
        () => User.use({ key: testUser.key }),
        { wrapper },
      );
      await waitFor(() => expect(result2.current).not.toBeNull());
      expect(result2.current).toEqual(result1.current);
    });
  });

  describe("useForm", () => {
    describe("create mode", () => {
      it("should initialize with default values for new user", async () => {
        const { result } = renderHook(() => User.useForm({ query: null }), {
          wrapper,
        });

        await waitFor(() => expect(result.current.variant).toBe("success"));

        const formData = result.current.form.value();
        expect(formData.username).toBe("");
        expect(formData.name).toBe("");
        expect(formData.password).toBe("");
      });

      it("should create a new user on save", async () => {
        const { result } = renderHook(() => User.useForm({ query: null }), {
          wrapper,
        });

        await waitFor(() => expect(result.current.variant).toBe("success"));

        const username = `test-form-${id.create()}`;
        act(() => {
          result.current.form.set(path.username, username);
          result.current.form.set(path.name, "Form Test");
          result.current.form.set(path.password, "synnax-password");
          result.current.form.set(path.role, role.key);
        });

        await act(async () => {
          result.current.save();
        });

        await waitFor(async () => {
          const [p] = await client.auth.passwords.retrieve({ usernames: [username] });
          const created = await client.users.retrieve(p.subject.key);
          expect(created.name).toEqual("Form Test");
          expect(created.role).toEqual(role.key);
        });
      });

      it("should remove the new user when its username is taken", async () => {
        const { username } = await createTestUser(client, { role: role.key });
        const { result } = renderHook(() => User.useForm({ query: null }), {
          wrapper,
        });
        await waitFor(() => expect(result.current.variant).toBe("success"));
        const name = `taken-${id.create()}`;
        act(() => {
          result.current.form.set(path.username, username);
          result.current.form.set(path.name, name);
          result.current.form.set(path.password, "synnax-password");
          result.current.form.set(path.role, role.key);
        });
        await act(async () => {
          result.current.save();
        });
        await waitFor(() => expect(result.current.variant).toBe("error"));
        const users = await client.users.retrieve({});
        expect(users.filter((u) => u.name === name)).toHaveLength(0);
      });

      it("should create a user with no password", async () => {
        const { result } = renderHook(() => User.useForm({ query: null }), {
          wrapper,
        });
        await waitFor(() => expect(result.current.variant).toBe("success"));
        act(() => {
          result.current.form.set(path.name, "No Password");
          result.current.form.set(path.role, role.key);
        });
        await act(async () => {
          result.current.save();
        });
        await waitFor(() => expect(result.current.form.value().key).toBeDefined());
        const key = result.current.form.value().key;
        if (key == null) throw new Error("no user key");
        const subject = user.resourceID(key);
        expect((await client.users.retrieve(key)).name).toBe("No Password");
        expect(await client.auth.passwords.retrieve({ subjects: [subject] })).toEqual(
          [],
        );
      });

      it("should validate required fields", async () => {
        const { result } = renderHook(() => User.useForm({ query: null }), {
          wrapper,
        });

        await waitFor(() => expect(result.current.variant).toBe("success"));

        await act(async () => {
          result.current.save();
        });

        expect(result.current.form.get(path.name).status.variant).toBe("error");
        expect(result.current.form.get(path.role).status.variant).toBe("error");
        expect(result.current.form.get(path.username).status.variant).toBe("success");
        expect(result.current.form.get(path.password).status.variant).toBe("success");
      });
    });
  });
});

describe("User.formSchema", () => {
  const VALUES = {
    username: "",
    password: "",
    name: "Ada",
    role: "6c4f5e8a-2b3d-4f1a-9c7e-1d2e3f4a5b6c",
  };

  const errorPaths = (values: Partial<typeof VALUES>) =>
    User.formSchema
      .safeParse({ ...VALUES, ...values })
      .error?.issues.map(({ path }) => path.join("."));

  it("should accept a name and a role alone", () => {
    expect(errorPaths({})).toBeUndefined();
  });

  it("should accept a username with a password", () => {
    expect(
      errorPaths({ username: "ada", password: "synnax-password" }),
    ).toBeUndefined();
  });

  it("should require a password with a username", () => {
    expect(errorPaths({ username: "ada" })).toEqual(["password"]);
  });

  it("should require a username with a password", () => {
    expect(errorPaths({ password: "synnax-password" })).toEqual(["username"]);
  });

  it.each([
    ["a space", "bad name"],
    ["more than 64 characters", "a".repeat(65)],
  ])("should report %s in the username on its field", (_, username) => {
    expect(errorPaths({ username, password: "synnax-password" })).toEqual(["username"]);
  });

  it.each([
    ["fewer than 15 characters", "a".repeat(14)],
    ["more than 256 characters", "a".repeat(257)],
  ])("should report %s in the password on its field", (_, password) => {
    expect(errorPaths({ username: "ada", password })).toEqual(["password"]);
  });

  it("should report a bad username and a missing password together", () => {
    expect(errorPaths({ username: "bad name" })).toEqual(["password", "username"]);
  });

  it("should report every bad field together", () => {
    const paths = errorPaths({ name: "", role: "", username: "bad name" });
    expect(new Set(paths)).toEqual(new Set(["name", "password", "role", "username"]));
  });

  it("should report the name and the pair together", () => {
    expect(errorPaths({ name: "", username: "ada" })).toEqual(["name", "password"]);
  });
});
