// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  connection,
  core,
  framer,
  link,
  secret,
  status,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, beforeAll, describe, expect, it, vi } from "vitest";

import { CoreLink } from "@/feature/core-link";
import { Task } from "@/feature/task";
import {
  awaitConnected,
  createIdleLink,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import { Version } from "@/platform/version";
import {
  awaitTextEditing,
  CaptureStatuses,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  createTestClientWithGrants,
  openContextMenu,
} from "@/testutil";

const client = createTestClient();

// The table lists every link of the Core, so each test removes what it made.
const names: string[] = [];

const createLink = async (name = uniqueName("Central")): Promise<link.Link> => {
  names.push(name);
  return await createIdleLink(client, name);
};

/** Returns which of the keys the Core still holds. */
const stored = async <K,>(
  records: {
    retrieve: (params: { where: { key: { in: K[] } } }) => Promise<{ key: K }[]>;
  },
  keys: K[],
): Promise<K[]> => {
  if (keys.length === 0) return [];
  const found = await records.retrieve({ where: { key: { in: keys } } });
  return found.map(({ key }) => key);
};

interface RenderOptions {
  as?: Synnax;
  coreName?: string;
  /** Whether the connection to this Core is lost. */
  isUnreachable?: boolean;
}

const renderCores = async ({
  as = client,
  coreName = "Engine",
  isUnreachable = false,
}: RenderOptions = {}) => {
  const connected = await as.connect();
  assert(connected.variant !== "error");
  const connectionStatus: connection.Status = isUnreachable
    ? {
        ...connection.DEFAULT_STATUS,
        variant: "error",
        details: { ...connection.DEFAULT_STATUS.details, reason: "unreachable" },
      }
    : { ...connected, details: { ...connected.details, coreName } };
  const { wrapper } = await createConsoleWrapper({ client: as, connectionStatus });
  let statuses: Status.NotificationSpec[] = [];
  // The delete dialog lists the tasks that use a link as tree items.
  render(
    <Tree.Provider items={Task.TREE_ITEMS}>
      <CoreLink.Cores />
      <Modals.Stack />
      <CaptureStatuses onStatuses={(s) => (statuses = s)} />
    </Tree.Provider>,
    { wrapper },
  );
  return { statuses: () => statuses, version: connected.details.nodeVersion };
};

const findLine = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("option", { name });

const rename = async (name: string, id: string, next: string): Promise<void> => {
  await openContextMenu(name);
  await clickAndSettle("Rename");
  commitTextEdit(await awaitTextEditing(id), next);
};

describe("CoreLink.Cores", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
  });

  afterEach(async () => {
    // Unmount first, or the table would watch the deletions below.
    cleanup();
    vi.restoreAllMocks();
    await deleteMade(client, names.splice(0));
  });

  it("should list this Core first, with its version", async () => {
    // It sorts before this Core by name.
    const { name } = await createLink(uniqueName("A Core"));
    const { version } = await renderCores();
    assert(version != null, "the Core gave no version");
    await findLine(name);
    const [first] = screen.getAllByRole("option");
    expect(first).toBe(await findLine("Engine"));
    within(first).getByText("This Core");
    within(first).getByText("Connected");
    within(first).getByText(Version.format(version));
  });

  it("should say since when a link is not connected", async () => {
    const { name } = await createLink();
    await renderCores();
    const line = within(await findLine(name));
    await line.findByText("Not connected");
    line.getByText(/^since \d\d:\d\d/);
  });

  it("should give no time while this Core is out of reach", async () => {
    const { name } = await createLink();
    await renderCores({ isUnreachable: true });
    const line = within(await findLine(name));
    // The status, and the version of a Core that never answered.
    await waitFor(() => expect(line.getAllByText("Unknown")).toHaveLength(2));
    expect(line.queryByText(/^since/)).toBeNull();
  });

  it("should list a Core that is connected while the table shows", async () => {
    await renderCores();
    await findLine("Engine");
    const { name } = await createLink();
    await findLine(name);
  });

  it("should rename a link", async () => {
    const { key, name } = await createLink();
    await renderCores();
    await findLine(name);
    const renamed = uniqueName("Renamed");
    names.push(renamed);
    await rename(name, `${key}-name`, renamed);
    await waitFor(async () =>
      expect((await client.links.retrieve({ key })).name).toBe(renamed),
    );
  });

  it("should say why a link does not take the name of another one", async () => {
    const taken = await createLink();
    const { key, name } = await createLink();
    const { statuses } = await renderCores();
    await findLine(name);
    await rename(name, `${key}-name`, taken.name);
    await waitFor(() =>
      expect(statuses().map(({ message }) => message)).toContain(
        "Failed to rename link",
      ),
    );
    expect((await client.links.retrieve({ key })).name).toBe(name);
  });

  it("should try a new address of a link and keep the old one when no Core answers", async () => {
    const { key, name } = await createLink();
    await renderCores();
    await findLine(name);
    await openContextMenu(name);
    await clickAndSettle("Edit connection");
    const host = await screen.findByRole("textbox", { name: /Host/ });
    fireEvent.change(host, { target: { value: "127.0.0.1" } });
    const port = screen.getByRole("textbox", { name: /Port/ });
    fireEvent.change(port, { target: { value: "1" } });
    fireEvent.blur(port);
    fireEvent.click(findButton("Connect"));
    // No Core answers there, so the dialog stays and the old address comes back.
    await screen.findByText(
      new RegExp(`cannot reach ${name} at 127.0.0.1:1`),
      {},
      { timeout: 10_000 },
    );
    await expect(client.links.retrieve({ key })).resolves.toMatchObject({
      route: { address: { host: "central.example.com" } },
    });
  });

  it("should offer no new address for a link that the other Core opens", async () => {
    const { name, secret } = await createLink();
    const there = await client.users.create({
      name: uniqueName("Central"),
      role: (await client.access.roles.retrieve({}))[0].key,
    });
    names.push(there.name);
    await client.links.create({
      name: there.name,
      route: { type: "answer", user: there.key },
      secret,
    });
    await renderCores();
    await findLine(there.name);
    await openContextMenu(name);
    await screen.findByText("Edit connection");
    await openContextMenu(there.name);
    await waitFor(() => expect(screen.queryByText("Edit connection")).toBeNull());
    screen.getByText("Replace API key");
  });

  it("should replace the API key of a link", async () => {
    const { name, secret: key } = await createLink();
    const before = await client.secrets.retrieve(key);
    await renderCores();
    await findLine(name);
    await openContextMenu(name);
    await clickAndSettle("Replace API key");
    fireEvent.change(await screen.findByPlaceholderText("New value"), {
      target: { value: "another key" },
    });
    fireEvent.click(findButton("Replace"));
    await waitFor(async () => {
      const { updated } = await client.secrets.retrieve(key);
      expect(updated.after(before.updated)).toBe(true);
    });
  });

  it("should rename this Core", async () => {
    // Every spec file shares the Core, so its name stays as it is.
    const renameCore = vi.spyOn(client.core, "rename").mockResolvedValue();
    await renderCores();
    await findLine("Engine");
    await rename("Engine", "here-name", "Engine 2");
    await waitFor(() => expect(renameCore).toHaveBeenCalledWith("Engine 2"));
  });

  it("should open the dialog that links a Core", async () => {
    await renderCores();
    fireEvent.click(await screen.findByRole("button", { name: "Link a Core" }));
    within(await screen.findByRole("dialog")).getByText("Link a Core");
    findButton("Link");
  });

  it("should offer no change to a user who can only read", async () => {
    const { name } = await createLink();
    const reader = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
    });
    await renderCores({ as: reader });
    await findLine(name);
    expect(screen.queryByRole("button", { name: "Link a Core" })).toBeNull();
    await openContextMenu(name);
    await screen.findByText("Reload Console");
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Replace API key")).toBeNull();
  });

  it("should show nothing to a user who may not see links", async () => {
    const as = await createTestClientWithGrants(client, {
      retrieve: [core.RESOURCE_ID],
    });
    await renderCores({ as });
    // The grants arrive after the first draw.
    await expect(screen.findByText("Cores", {}, { timeout: 1500 })).rejects.toThrow();
  });

  it("should let a user who can only update the Core rename nothing else", async () => {
    const { name } = await createLink();
    const as = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
      update: [core.RESOURCE_ID],
    });
    await renderCores({ as });
    await findLine(name);
    await openContextMenu("Engine");
    await screen.findByText("Rename");
    await openContextMenu(name);
    await waitFor(() => expect(screen.queryByText("Rename")).toBeNull());
  });

  describe("delete", () => {
    const users: user.Key[] = [];
    const secrets: secret.Key[] = [];

    afterEach(async () => {
      cleanup();
      await deleteMade(client, names.splice(0));
      await client.secrets.delete(await stored(client.secrets, secrets.splice(0)));
      await client.users.delete(await stored(client.users, users.splice(0)));
    });

    /** Creates a link with a user of its own, which another Core logs in as. */
    const createLogin = async (
      route: (key: user.Key) => link.New["route"],
    ): Promise<link.Link> => {
      const name = uniqueName("Central");
      names.push(name);
      const [viewer] = await client.access.roles.retrieve({
        where: { name: { eq: "Viewer" } },
      });
      const { key } = await client.users.create({ name, role: viewer.key });
      users.push(key);
      const { key: apiKey } = await client.secrets.create({
        name: `${name} API key`,
        source: "stored",
        value: "key",
      });
      secrets.push(apiKey);
      return await client.links.create({
        name,
        route: route(key),
        secret: apiKey,
      });
    };

    /** Creates a link that another Core opens. */
    const createAnswer = async (): Promise<link.Link> =>
      await createLogin((key) => ({ type: "answer", user: key }));

    const userOf = ({ route }: link.Link): user.Key => {
      assert(route.user != null);
      return route.user;
    };

    /** Reads which of the records of a link this Core still has. */
    const retrieveLeft = async (l: link.Link) => ({
      link: (await stored(client.links, [l.key])).length === 1,
      user: (await stored(client.users, [userOf(l)])).length === 1,
      secret: (await stored(client.secrets, [l.secret])).length === 1,
    });

    const openDelete = async (name: string, as?: Synnax) => {
      const rendered = await renderCores({ as });
      await openContextMenu(name);
      await clickAndSettle("Delete");
      const dialog = await screen.findByRole("dialog");
      within(dialog).getByText(`Are you sure you want to delete the link ${name}?`);
      await within(dialog).findByText(
        new RegExp(`^The user of this Core on ${name} stays`),
      );
      return { ...rendered, dialog };
    };

    it("should delete a link with its user and its secret", async () => {
      const l = await createAnswer();
      const { name } = l;
      const { dialog } = await openDelete(name);
      within(dialog).getByText(
        `${name} can no longer log in to this Core. This also deletes the user ` +
          `${name} with its API keys, and the secret ${name} API key. This action ` +
          "cannot be undone.",
      );
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await retrieveLeft(l)).toEqual({
          link: false,
          user: false,
          secret: false,
        }),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should delete the user that calls back over a link of this Core", async () => {
      const l = await createLogin((key) => ({
        type: "dial",
        address: { host: "central.example.com" },
        user: key,
      }));
      await openDelete(l.name);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await retrieveLeft(l)).toEqual({
          link: false,
          user: false,
          secret: false,
        }),
      );
    });

    it("should keep the backups of the other Core unless the box is ticked", async () => {
      const name = uniqueName("Central");
      names.push(name);
      const { key } = await createLinkToItself(client, name, "Viewer with backups");
      await awaitConnected(client, key);
      const backups = { interval: TimeSpan.days(1), keep: 100 };
      await client.links.dispatch(key, link.set({ path: ["backups"], value: backups }));
      await waitFor(async () =>
        expect(await client.links.backups.retrieve()).not.toHaveLength(0),
      );
      const { dialog } = await openDelete(name);
      within(dialog).getByText(
        new RegExp(`Engine makes no more backups of ${name}\\.`),
      );
      const box = within(dialog).getByRole<HTMLInputElement>("checkbox", {
        name: /^Also delete its \d+ backups?$/,
      });
      expect(box.checked).toBe(false);
      fireEvent.click(box);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await client.links.backups.retrieve()).toHaveLength(0),
      );
      expect(await stored(client.links, [key])).toEqual([]);
    });

    it("should read what the delete touches once while it is open", async () => {
      const { name } = await createAnswer();
      const read = vi.spyOn(client.auth.passwords, "retrieve");
      const { dialog } = await openDelete(name);
      const box = within(dialog).getByRole("checkbox");
      fireEvent.click(box);
      await within(dialog).findByText(/can still log in/);
      fireEvent.click(box);
      await within(dialog).findByText(/can no longer log in/);
      expect(read).toHaveBeenCalledTimes(1);
      read.mockRestore();
    });

    it("should keep the user when the box is cleared", async () => {
      const l = await createAnswer();
      const { name } = l;
      const { dialog } = await openDelete(name);
      fireEvent.click(within(dialog).getByRole("checkbox"));
      await within(dialog).findByText(
        `${name} can still log in to this Core as the user ${name}. This also ` +
          `deletes the secret ${name} API key. This action cannot be undone.`,
      );
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await retrieveLeft(l)).toEqual({
          link: false,
          user: true,
          secret: false,
        }),
      );
    });

    it("should not offer first to delete a user that has a password", async () => {
      const l = await createAnswer();
      await client.auth.passwords.create({
        subject: user.resourceID(userOf(l)),
        username: l.name,
        password: uniqueName("password"),
      });
      const { dialog } = await openDelete(l.name);
      expect(within(dialog).getByRole("checkbox")).toHaveProperty("checked", false);
    });

    it("should keep a secret that another link uses", async () => {
      const l = await createAnswer();
      const other = uniqueName("Other");
      names.push(other);
      await client.links.create({
        name: other,
        route: { type: "dial", address: { host: "central.example.com" } },
        secret: l.secret,
      });
      await openDelete(l.name);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await retrieveLeft(l)).toEqual({
          link: false,
          user: false,
          secret: true,
        }),
      );
    });

    it("should say why the Core refuses and stay open", async () => {
      const l = await createAnswer();
      const everything = [
        link.TYPE_RESOURCE_ID,
        secret.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
      ];
      // The delete of a link also deletes its status, which this person may not.
      const as = await createTestClientWithGrants(client, {
        retrieve: everything,
        delete: [link.TYPE_RESOURCE_ID, secret.TYPE_RESOURCE_ID],
      });
      const { statuses } = await openDelete(l.name, as);
      fireEvent.click(findButton("Delete"));
      await waitFor(() =>
        expect(statuses().map(({ message }) => message)).toContain(
          "Failed to delete link",
        ),
      );
      screen.getByRole("dialog");
      expect(await retrieveLeft(l)).toEqual({ link: true, user: true, secret: true });
    });

    it("should say that only an Owner can delete the user", async () => {
      const l = await createAnswer();
      const everything = [
        link.TYPE_RESOURCE_ID,
        secret.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
      ];
      const as = await createTestClientWithGrants(client, {
        retrieve: everything,
        delete: [link.TYPE_RESOURCE_ID, secret.TYPE_RESOURCE_ID],
      });
      const { dialog } = await openDelete(l.name, as);
      const box = within(dialog).getByRole("checkbox");
      expect(box).toHaveProperty("disabled", true);
      expect(box).toHaveProperty("checked", false);
      within(dialog).getByText("Only an Owner can delete the user.");
    });

    it("should keep a user that the person may not see", async () => {
      const l = await createAnswer();
      // The grants of the Console specs always hold a retrieve of users.
      const as = await createTestClientWithPolicy(client, [
        {
          name: "see",
          objects: [
            access.role.TYPE_RESOURCE_ID,
            access.policy.TYPE_RESOURCE_ID,
            framer.TYPE_RESOURCE_ID,
            link.TYPE_RESOURCE_ID,
            secret.TYPE_RESOURCE_ID,
            status.TYPE_RESOURCE_ID,
          ],
          actions: ["retrieve"],
        },
        {
          name: "delete",
          // The delete of a link also deletes its status.
          objects: [
            link.TYPE_RESOURCE_ID,
            secret.TYPE_RESOURCE_ID,
            status.TYPE_RESOURCE_ID,
          ],
          actions: ["delete"],
        },
      ]);
      const { dialog } = await openDelete(l.name, as);
      within(dialog).getByText(/can still log in to this Core\. An Owner can delete/);
      expect(within(dialog).queryByRole("checkbox")).toBeNull();
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => expect((await retrieveLeft(l)).link).toBe(false));
      expect((await retrieveLeft(l)).user).toBe(true);
    });

    it("should keep a secret that the person may not see", async () => {
      const l = await createAnswer();
      const everything = [
        link.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
      ];
      const as = await createTestClientWithGrants(client, {
        retrieve: everything,
        // The delete of a user also takes it out of its role.
        update: [access.role.TYPE_RESOURCE_ID],
        // The delete of a link also deletes its status.
        delete: [link.TYPE_RESOURCE_ID, status.TYPE_RESOURCE_ID, user.TYPE_RESOURCE_ID],
      });
      const { dialog } = await openDelete(l.name, as);
      expect(within(dialog).queryByText(/the secret/)).toBeNull();
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => expect((await retrieveLeft(l)).link).toBe(false));
      expect((await retrieveLeft(l)).secret).toBe(true);
    });
  });
});
