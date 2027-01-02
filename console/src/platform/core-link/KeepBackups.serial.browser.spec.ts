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
    const name = uniqueName("Hall");
    onTestFinished(async () => await deleteMade(client, [name]));
    const idle = await createIdleLink(client, name);
    await open({ ...idle, backups: DAILY }, { stored: 7 });
    expect(screen.queryByText(/^Save deletes/)).toBeNull();
    type(/Keep the last/, "5");
    await screen.findByText("Save deletes the 2 oldest backups.");
    type(/Keep the last/, "6");
    await screen.findByText("Save deletes the oldest backup.");
  });

  it.each([
    { title: "another link keeps them", cluster: uuid.create() },
    { title: "another link never said where it leads", cluster: undefined },
  ])("should not say that Save deletes backups while $title", async ({ cluster }) => {
    const names = [uniqueName("Hall"), uniqueName("Hall_spare")];
    onTestFinished(async () => await deleteMade(client, names));
    const [idle, spare] = await Promise.all(
      names.map(async (name) => await createIdleLink(client, name)),
    );
    const details = link.statusDetailsZ.parse({
      link: spare.key,
      state: "disconnected",
      cluster,
    });
    const sharer: link.Link = {
      ...spare,
      backups: DAILY,
      status: status.create<typeof link.statusDetailsZ>({
        key: spare.key,
        name: spare.name,
        variant: "info",
        message: "Disconnected",
        time: TimeStamp.now(),
        details,
      }),
    };
    await open({ ...idle, backups: DAILY }, { stored: 9, sharers: [sharer] });
    type(/Keep the last/, "5");
    await vi.waitFor(() =>
      expect(screen.queryByText("Save deletes the 4 oldest backups.")).toBeNull(),
    );
    if (cluster == null) expect(screen.queryByText(/^Save deletes/)).toBeNull();
    else await screen.findByText("Save deletes the 2 oldest backups.");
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
