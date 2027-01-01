// Copyright 2026 Synnax Labs, Inc.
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
  rack,
  resource,
  secret,
  status,
  type Synnax,
  task,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { resolve } from "@synnaxlabs/lyra/styletest";
import { Size, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import {
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { CoreLink } from "@/feature/core-link";
import { hideOtherProblems, showOwnLinks } from "@/feature/core-link/testutil";
import { Task } from "@/feature/task";
import { Core } from "@/platform/core";
import {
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

/** Stands for the service of a Core. It says which Core it would show and change. */
const Name = (): ReactElement => <p>Service of {Core.useScope()?.name ?? "here"}</p>;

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
  showOwnLinks(as, names);
  const { wrapper } = await createConsoleWrapper({ client: as, connectionStatus });
  let statuses: Status.NotificationSpec[] = [];
  // The delete dialog lists the tasks that use a link as tree items.
  render(
    <Tree.Provider items={Task.TREE_ITEMS}>
      <CoreLink.Cores service={<Name />} />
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
  /** What hideOtherProblems keeps. */
  const shown: string[] = [];

  beforeEach(() => hideOtherProblems(shown));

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
    // The state, and the version of a Core that never answered.
    await waitFor(() => expect(line.getAllByText("Unknown")).toHaveLength(2));
    expect(line.queryByText(/^since/)).toBeNull();
  });

  it("should list a Core that is connected while the table shows", async () => {
    const name = uniqueName("Central");
    names.push(name);
    await renderCores();
    await findLine("Engine");
    await createLink(name);
    await findLine(name);
  });

  it("should rename a link", async () => {
    const { key, name } = await createLink();
    const renamed = uniqueName("Renamed");
    names.push(renamed);
    await renderCores();
    await findLine(name);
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

  describe("state", () => {
    const problems: status.Key[] = [];
    const tasks: task.Key[] = [];

    afterEach(async () => {
      // A link that a task uses cannot go.
      cleanup();
      await client.tasks.delete(tasks.splice(0));
      await client.statuses.delete(problems.splice(0));
      shown.length = 0;
    });

    /** Links the Core to itself, so it is the linked Core too. */
    const createLive = async (role?: string): Promise<link.Link> => {
      const name = uniqueName("Bench");
      names.push(name);
      return await createLinkToItself(client, name, role);
    };

    /** Delays each read of the statuses of linked Cores. */
    const delayLinkedStatuses = (delay: TimeSpan): void => {
      const real = globalThis.fetch;
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
        const url = input instanceof Request ? input.url : input.toString();
        if (/\/link\/.*\/status\/retrieve/.test(url)) await sleep.sleep(delay);
        return await real(input, init);
      });
    };

    const setProblem = async (
      key: string,
      message: string,
      variant: "error" | "warning" = "error",
    ): Promise<void> => {
      const id = `storage_fault/${uniqueName(key)}`;
      problems.push(id);
      shown.push(id);
      await client.statuses.set({ key: id, name: "", variant, message });
    };

    it("should name the worst problem, since when, and how many more", async () => {
      const { name } = await createLive();
      await setProblem("low", "Disk nearly full", "warning");
      await setProblem("full", "Data is not being saved");
      await renderCores();
      const line = within(await findLine(name));
      await line.findByText("Data is not being saved");
      line.getByText(/^since \d\d:\d\d, and \d+ more$/);
      expect(line.queryByText("Connected")).toBeNull();
    });

    /** Waits until the Core knows that nothing answers behind the link. */
    const createAway = async (name: string): Promise<string> => {
      const { key } = await createLink(name);
      await waitFor(async () => {
        const { status } = await client.links.retrieve({ key, includeStatus: true });
        expect(status?.details.state).toBe("disconnected");
      });
      return name;
    };

    const listed = (): (string | null)[] =>
      screen.getAllByRole("option").map((line) => line.ariaLabel);

    it("should list Cores that are away before one with a problem, the oldest first", async () => {
      const { name } = await createLive();
      await setProblem("full", "Data is not being saved");
      const older = await createAway(uniqueName("Z Core"));
      const newer = await createAway(uniqueName("Y Core"));
      await renderCores();
      await within(await findLine(name)).findByText("Data is not being saved");
      await waitFor(() => expect(listed()).toEqual(["Engine", older, newer, name]));
    });

    it("should keep a long status away from the version", async () => {
      const { name } = await createLive();
      await setProblem("full", "Data is not being saved ".repeat(10).trim());
      const { version: running } = await renderCores();
      assert(running != null, "the Core gave no version");
      const line = within(await findLine(name));
      const since = await line.findByText(/^since/);
      const version = line.getByText(Version.format(running));
      const room =
        version.getBoundingClientRect().left - since.getBoundingClientRect().right;
      expect(room).toBeGreaterThan(parseFloat(resolve("2rem", "width")));
    });

    it("should list a Core of another release with the problems and say why", async () => {
      const away = await createAway(uniqueName("Z Core"));
      const other = await createAway(uniqueName("Y Core"));
      const { status, key } = await client.links.retrieve({
        name: other,
        includeStatus: true,
      });
      assert(status != null);
      const description = `${other} runs 0.1.0. Update it.`;
      await client.statuses.set({
        ...status,
        variant: "warning",
        message: "Needs an update",
        description,
        details: { ...status.details, state: "other_release" },
      });
      await renderCores();
      const line = within(await findLine(other));
      await line.findByText("Needs an update");
      // The time of this status starts again at each connect.
      expect(line.queryByText(/^since/)).toBeNull();
      await waitFor(() => {
        const lines = listed();
        expect(lines.indexOf(away)).toBeLessThan(lines.indexOf(other));
      });
      fireEvent.click(await findLine(other));
      const details = within(await screen.findByLabelText(`${other} details`));
      await details.findByText(description);
      expect(details.queryByText(/^Service of/)).toBeNull();
      const { state } = (await client.links.retrieve({ key, includeStatus: true }))
        .status!.details;
      expect(state).toBe("other_release");
    });

    it("should move no line while details are open or the pointer is there", async () => {
      const { name } = await createLive();
      const away = uniqueName("A Core");
      names.push(away);
      await renderCores();
      await within(await findLine(name)).findByText("Connected");
      fireEvent.click(await findLine(name));
      await screen.findByLabelText(`${name} details`);
      await createAway(away);
      await within(await findLine(away)).findByText("Not connected");
      const isFirst = (): boolean => listed().indexOf(away) < listed().indexOf(name);
      expect(isFirst()).toBe(false);
      fireEvent.pointerEnter(await findLine(name));
      fireEvent.click(await findLine(name));
      await waitFor(() =>
        expect(screen.queryByLabelText(`${name} details`)).toBeNull(),
      );
      expect(isFirst()).toBe(false);
      fireEvent.pointerLeave(await findLine(name));
      await waitFor(() => expect(isFirst()).toBe(true));
    });

    it("should show the service of the Core that a person clicks", async () => {
      const { name } = await createLive();
      await renderCores();
      const line = await findLine(name);
      await within(line).findByText("Connected");
      fireEvent.click(line);
      await screen.findByText(`Service of ${name}`);
      fireEvent.click(await findLine("Engine"));
      await screen.findByText("Service of here");
      expect(screen.queryByText(`Service of ${name}`)).toBeNull();
    });

    it("should not wait for a Core that does not answer", async () => {
      const { name } = await createLive();
      await setProblem("full", "Data is not being saved");
      delayLinkedStatuses(TimeSpan.minutes(1));
      await renderCores();
      const here = within(await findLine("Engine"));
      await here.findByText("Data is not being saved");
      const line = within(await findLine(name));
      line.getByText("Reading");
      expect(line.queryByText("Connected")).toBeNull();
      await line.findByText("No answer", {}, { timeout: 8_000 });
      fireEvent.click(await findLine(name));
      const details = within(await screen.findByLabelText(`${name} details`));
      details.getByText("The Core did not answer within 4s.");
    });

    it("should not call a slow answer a problem", async () => {
      const { name } = await createLive();
      delayLinkedStatuses(TimeSpan.seconds(3));
      await renderCores();
      const line = within(await findLine(name));
      const seen: string[] = [];
      const observer = new MutationObserver(() => {
        if (line.queryByText("No answer") != null) seen.push("No answer");
      });
      observer.observe(document.body, { childList: true, subtree: true });
      await line.findByText("Connected", {}, { timeout: 8_000 });
      observer.disconnect();
      expect(seen).toEqual([]);
    });

    it("should not show the task that copies data to another Core", async () => {
      const { key, name } = await createLive();
      const made = await client.tasks.create({
        name: uniqueName("Copy data"),
        type: link.copy.TASK_TYPE,
        config: { link: key },
      });
      tasks.push(made.key);
      shown.push(resource.idToString(task.resourceID(made.key)));
      await client.statuses.set({
        key: `task:${made.key}`,
        owner: task.resourceID(made.key),
        name: made.name,
        variant: "error",
        message: "Cannot copy",
        details: { running: false },
      });
      await setProblem("low", "Disk nearly full", "warning");
      await renderCores();
      const line = await findLine(name);
      await within(line).findByText("Disk nearly full");
      fireEvent.click(line);
      const details = within(await screen.findByLabelText(`${name} details`));
      await details.findByText("Storage");
      expect(screen.queryByText(new RegExp(made.name))).toBeNull();
      expect(screen.queryByText(/Cannot copy/)).toBeNull();
    });

    it("should count a stopped Driver and its tasks as one problem", async () => {
      const { key: rackKey, name: cabinet } = await client.racks.create({
        name: uniqueName("Cabinet"),
      });
      const made = await client.tasks.create({
        name: uniqueName("Pressures"),
        type: "ni_analog_read",
        rack: rackKey,
        config: {},
      });
      onTestFinished(async () => {
        await client.tasks.delete([made.key]);
        await client.racks.delete([rackKey]);
      });
      shown.push(
        resource.idToString(rack.resourceID(rackKey)),
        resource.idToString(task.resourceID(made.key)),
      );
      await client.statuses.set({
        key: `rack:${rackKey}`,
        owner: rack.resourceID(rackKey),
        name: cabinet,
        variant: "warning",
        message: "Driver not running",
      });
      await client.statuses.set({
        key: `task:${made.key}`,
        owner: task.resourceID(made.key),
        name: made.name,
        variant: "error",
        message: "Task stopped responding",
        details: { running: false, rack: rackKey },
      });
      const { name } = await createLive();
      await renderCores();
      const line = await findLine(name);
      await within(line).findByText(/^since/);
      fireEvent.click(line);
      const details = within(await screen.findByLabelText(`${name} details`));
      await details.findByText(cabinet);
      expect(details.queryByText(made.name)).toBeNull();
    });

    describe("last backup", () => {
      const createBackupTask = async (key: link.Key): Promise<task.Key> => {
        const made = await client.tasks.create({
          name: uniqueName("Back up"),
          type: link.backup.TASK_TYPE,
          config: { link: key },
        });
        tasks.push(made.key);
        return made.key;
      };

      const openBackups = async (name: string) => {
        await renderCores();
        fireEvent.click(await findLine(name));
        const details = within(await screen.findByLabelText(`${name} details`));
        await details.findByText("Last backup");
        return details;
      };

      it("should say that nothing backs up the Core", async () => {
        const { name } = await createLink();
        (await openBackups(name)).getByText("No backup");
      });

      it("should say that a person stopped the backups", async () => {
        const { key, name } = await createLink();
        await createBackupTask(key);
        (await openBackups(name)).getByText("Backups stopped");
      });

      it("should show the age of the newest backup while the task works", async () => {
        const { key, name } = await createLink();
        const made = await createBackupTask(key);
        await client.statuses.set({
          key: `task:${made}`,
          owner: task.resourceID(made),
          name: "Back up",
          variant: "success",
          message: "Backed up",
          details: { running: true },
        });
        const now = TimeStamp.now();
        vi.spyOn(client.links.backups, "retrieve").mockResolvedValue(
          [3, 2].map((days) => ({
            link: key,
            name,
            time: now.sub(TimeSpan.days(days)),
            version: "0.63.0",
            size: new Size(1e6),
          })),
        );
        const details = await openBackups(name);
        details.getByText("2d ago");
        expect(details.queryByText(/stopped/)).toBeNull();
      });
    });

    it("should name the version of a linked Core", async () => {
      const { name } = await createLive();
      const { version } = await renderCores();
      assert(version != null, "the Core gave no version");
      await within(await findLine(name)).findByText(Version.format(version));
    });

    it("should show each state as a dot with its words", async () => {
      const idle = await createLink();
      const { name } = await createLive();
      await renderCores();
      const isDotted = (text: HTMLElement): boolean =>
        text.querySelector("svg") != null;
      const line = within(await findLine(name));
      expect(isDotted(await line.findByText("Connected"))).toBe(true);
      const away = within(await findLine(idle.name));
      expect(isDotted(await away.findByText("Not connected"))).toBe(true);
      await setProblem("low", "Disk almost full", "warning");
      const problem = await line.findByText("Disk almost full", {}, { timeout: 8_000 });
      expect(isDotted(problem)).toBe(true);
    });

    it("should let a link with the role Engineer show each problem", async () => {
      const { name } = await createLive("Engineer");
      await setProblem("low", "Disk almost full");
      await renderCores();
      const line = await findLine(name);
      await within(line).findByText("Disk almost full");
      fireEvent.click(line);
      const details = within(await screen.findByLabelText(`${name} details`));
      await details.findByText("Storage");
      details.getByText("Disk almost full");
    });
  });

  describe("delete", () => {
    const users: user.Key[] = [];
    const secrets: secret.Key[] = [];
    const tasks: task.Key[] = [];

    afterEach(async () => {
      cleanup();
      await client.tasks.delete(await stored(client.tasks, tasks.splice(0)));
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

    const createBackup = async (
      l: link.Link,
    ): Promise<Pick<task.Task, "key" | "name">> => {
      const { key, name } = await client.tasks.create({
        name: uniqueName("Backup"),
        type: link.backup.TASK_TYPE,
        config: link.backup.taskConfigZ.parse({ link: l.key }),
      });
      tasks.push(key);
      return { key, name };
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

    it("should delete a task that uses the link only when asked", async () => {
      const l = await createAnswer();
      const backup = await createBackup(l);
      const { dialog } = await openDelete(l.name);
      within(dialog).getByText("This task uses the link:");
      await within(dialog).findByText(backup.name);
      expect(findButton("Delete").getAttribute("aria-disabled")).toBe("true");
      fireEvent.click(
        within(dialog).getByRole("checkbox", { name: "Also delete the task" }),
      );
      await waitFor(() =>
        expect(findButton("Delete").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findButton("Delete"));
      await waitFor(async () =>
        expect(await stored(client.tasks, [backup.key])).toEqual([]),
      );
      expect((await retrieveLeft(l)).link).toBe(false);
    });

    it("should say why the Core refuses and stay open", async () => {
      const l = await createAnswer();
      const { statuses } = await openDelete(l.name);
      // It starts to use the link after the dialog read what does.
      await createBackup(l);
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
