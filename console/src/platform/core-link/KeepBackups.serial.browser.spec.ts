// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status, type SynnaxParams, type user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestUser,
  testClientParams,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";

import { CoreLink } from "@/platform/core-link";
import {
  awaitConnected,
  createIdleLink,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import {
  findButton,
  findLastButton,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import { clickAndSettle } from "@/testutil";

const client = createTestClient();

const type = (name: string | RegExp, value: string): void => {
  const input = screen.getByRole("textbox", { name });
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const typeLogin = async (
  {
    username,
    password,
  }: Pick<SynnaxParams, "username" | "password"> = testClientParams(),
): Promise<void> => {
  assert(username != null && password != null);
  await screen.findByRole("textbox", { name: /Username/ });
  type(/Username/, username);
  fireEvent.change(screen.getByLabelText(/Password/), { target: { value: password } });
};

/** Links the Core to itself, with a user of the given role. */
const createLive = async (role: string) => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  const { key } = await createLinkToItself(client, name, role);
  const live = await awaitConnected(client, key);
  const linked = await client.links.open(key);
  const holder = await linked.users.current.retrieve();
  return { live, holder };
};

const roleOf = async ({ key }: user.User): Promise<string> => {
  const { role } = await client.users.retrieve({ key });
  return (await client.access.roles.retrieve({ key: role })).name;
};

const backupsOf = async ({ key }: link.Link): Promise<link.Backups | undefined> =>
  (await client.links.retrieve({ key })).backups ?? undefined;

interface OpenOptions {
  stored?: number;
  sharers?: link.Link[];
  knows?: boolean;
}

const open = async (
  of: link.Link,
  { stored = 0, sharers = [], knows = false }: OpenOptions = {},
) => {
  const { host, port } = testCoreAddress();
  const { result } = await renderModalOpener(
    CoreLink.useKeepBackupsModal,
    [{ link: of, stored, sharers }],
    {
      client,
      preloadedState: knows
        ? createCoreState([createCore("Hall", { host, port })])
        : undefined,
    },
  );
  await screen.findByRole("dialog");
  return result;
};

const DAILY = { interval: TimeSpan.days(1), keep: 7 };

const createIdleLinks = async (...prefixes: string[]): Promise<link.Link[]> => {
  const names = prefixes.map((prefix) => uniqueName(prefix));
  onTestFinished(async () => await deleteMade(client, names));
  return await Promise.all(names.map((name) => createIdleLink(client, name)));
};

/** Returns the link as one that keeps backups, and that led to the given Core. */
const leadTo = (
  l: link.Link,
  cluster: string,
  state: link.State = "disconnected",
): link.Link => ({
  ...l,
  backups: DAILY,
  status: status.create<typeof link.statusDetailsZ>({
    key: l.key,
    name: l.name,
    variant: "info",
    message: "Disconnected",
    time: TimeStamp.now(),
    details: { link: l.key, state, cluster },
  }),
});

describe("CoreLink.useKeepBackupsModal", () => {
  it("should give the right with the login of a person and keep backups", async () => {
    const { live, holder } = await createLive("Viewer");
    await open(live);
    await screen.findByText(/may not make backups of .* yet. An Owner of/);
    await typeLogin();
    type(/Keep the last/, "3");
    fireEvent.click(findButton("Keep backups"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await roleOf(holder)).toBe("Viewer with backups");
    expect(await backupsOf(live)).toEqual({ ...DAILY, keep: 3 });
  });

  it("should add the right to the role that the user has at the save", async () => {
    const { live, holder } = await createLive("Viewer");
    await open(live);
    await screen.findByText(/there the role Viewer with backups\./);
    const [engineer] = await client.access.roles.retrieve({
      where: { name: { eq: "Engineer" } },
    });
    await client.users.setRole(holder.key, engineer.key);
    await typeLogin();
    fireEvent.click(findButton("Keep backups"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await roleOf(holder)).toBe("Managing Core with backups");
  });

  it("should change nothing with a login that may not give roles", async () => {
    const { live, holder } = await createLive("Viewer");
    const login = await createTestUser(client, { role: holder.role });
    await open(live);
    await screen.findByText(/may not make backups of .* yet. An Owner of/);
    await typeLogin(login);
    fireEvent.click(findButton("Keep backups"));
    await screen.findByText(/^This login may not give roles on .* as an Owner of/);
    expect(await roleOf(holder)).toBe("Viewer");
    expect(await backupsOf(live)).toBeUndefined();
  });

  it("should change nothing when another Core answers at the address", async () => {
    const { live, holder } = await createLive("Viewer");
    assert(live.status != null);
    const details = { ...live.status.details, cluster: uuid.create() };
    await open({ ...live, status: { ...live.status, details } });
    await screen.findByText(/may not make backups of .* yet. An Owner of/);
    await typeLogin();
    fireEvent.click(findButton("Keep backups"));
    await screen.findByText(/^Another Core answers/);
    expect(await roleOf(holder)).toBe("Viewer");
  });

  it("should give the user its old role back when the link is gone", async () => {
    const { live, holder } = await createLive("Viewer");
    await open(live);
    await screen.findByText(/may not make backups of .* yet. An Owner of/);
    await client.links.delete(live.key);
    await typeLogin();
    fireEvent.click(findButton("Keep backups"));
    await screen.findByText(/not found/);
    expect(await roleOf(holder)).toBe("Viewer");
  });

  it("should ask for no login when this Core may make backups", async () => {
    const { live } = await createLive("Viewer with backups");
    await open(live);
    await screen.findByText(/makes the first one at once/);
    await waitFor(() =>
      expect(findButton("Keep backups").className).not.toContain("disabled"),
    );
    fireEvent.click(findButton("Keep backups"));
    await waitFor(async () => expect(await backupsOf(live)).toEqual(DAILY));
    expect(screen.queryByText(/may not make backups/)).toBeNull();
  });

  it("should say how many backups a smaller number deletes", async () => {
    const [hall] = await createIdleLinks("Hall");
    await open(leadTo(hall, uuid.create()), { stored: 7 });
    expect(screen.queryByText(/^Save deletes/)).toBeNull();
    type(/Keep the last/, "5");
    await screen.findByText("Save deletes the 2 oldest backups.");
    type(/Keep the last/, "6");
    await screen.findByText("Save deletes the oldest backup.");
  });

  it("should count the larger number of another link to that Core", async () => {
    const [hall, spare] = await createIdleLinks("Hall", "Hall_spare");
    const cluster = uuid.create();
    const sharers = [leadTo(spare, cluster)];
    await open(leadTo(hall, cluster), { stored: 9, sharers });
    type(/Keep the last/, "5");
    await screen.findByText("Save deletes the 2 oldest backups.");
  });

  it("should say that the other link to that Core keeps its backups", async () => {
    const [hall, spare] = await createIdleLinks("Hall", "Hall_spare");
    const cluster = uuid.create();
    const sharers = [leadTo(spare, cluster)];
    await open(leadTo(hall, cluster), { stored: 9, sharers });
    await clickAndSettle("Stop backups");
    await screen.findByText(
      new RegExp(
        `still keeps backups of ${hall.name} over the link ${spare.name}\\. ` +
          "It deletes the 2 oldest ones\\.$",
      ),
    );
  });

  it("should say whom to ask when no built-in role adds only the right", async () => {
    const name = uniqueName("Hall");
    const { key: role } = await client.access.roles.create({
      name,
      description: "No rights",
    });
    onTestFinished(async () => {
      await deleteMade(client, [name]);
      const users = await client.users.retrieve({});
      const holders = users.filter((u) => u.role === role);
      await client.users.delete(holders.map(({ key }) => key));
      await client.access.roles.delete(role);
    });
    const { key } = await createLinkToItself(client, name, name);
    await open(await awaitConnected(client, key));
    await screen.findByText(/Ask an Owner of .* a role that may create backups\./);
    expect(screen.queryByRole("textbox", { name: /Username/ })).toBeNull();
  });

  it("should warn and still save when the other Core does not say the right", async () => {
    const [hall] = await createIdleLinks("Hall");
    // The link went down after the page read it.
    await open(leadTo(hall, uuid.create(), "connected"));
    await screen.findByText(new RegExp(`^${hall.name} does not say whether`));
    // The client sends the read again for several seconds before it gives up.
    screen.getByText("It has not answered yet. You can still save.");
    expect(findButton("Save").className).not.toContain("disabled");
  });

  it("should not save before it knows whether it needs a login", async () => {
    const { live } = await createLive("Viewer");
    await open(live);
    const save = findButton("Keep backups");
    expect(save.className).toContain("disabled");
    await screen.findByText(/may not make backups of .* yet. An Owner of/);
    expect(findButton("Keep backups").className).not.toContain("disabled");
  });

  it("should stop the backups and say what stays", async () => {
    const { live, holder } = await createLive("Viewer with backups");
    await client.links.dispatch(
      live.key,
      link.set({ path: ["backups"], value: DAILY }),
    );
    const kept = await client.links.retrieve({ key: live.key, includeStatus: true });
    assert(kept.backups != null);
    await open(kept, { stored: 2 });
    const stays = new RegExp(`The user ${holder.name} on ${live.name} can still`);
    // The dialog learns what the user may do from the other Core, and does not show it.
    // A waitFor looks again at each change of the page, and these clicks change it.
    await vi.waitFor(async () => {
      fireEvent.click(findButton("Stop backups"));
      await screen.findByText(`Stop the backups of ${live.name}?`);
      if (screen.queryByText(stays) != null) return;
      fireEvent.click(findLastButton("Cancel"));
      throw new Error("the dialog does not know the user yet");
    });
    screen.getByText(/It keeps the 2 backups that it has\./);
    const [, sure] = screen.getAllByRole("button", { name: /Stop backups/ });
    fireEvent.click(sure);
    await waitFor(async () => expect(await backupsOf(live)).toBeUndefined());
  });
});
