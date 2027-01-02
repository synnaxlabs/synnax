// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type replication } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, beforeAll, describe, expect, it } from "vitest";

import { Cluster } from "@/feature/cluster";
import { createWaitingLink, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { clickAndSettle, createConsoleWrapper, openContextMenu } from "@/testutil";

const client = createTestClient();

const names: string[] = [];
const policies: replication.policy.Key[] = [];

/** Links a Core that a person shut down. Returns its name and its cluster key. */
const createShutDown = async (): Promise<{ name: string; cluster: string }> => {
  const name = uniqueName("Pump room");
  const cluster = uuid.create();
  names.push(name);
  const made = await createWaitingLink(client, name);
  // The Core writes this status once, so it keeps the one from here.
  await client.statuses.set(
    {
      ...link.statusZ.parse(made.status),
      message: "Shut down",
      time: TimeStamp.now(),
      details: { link: made.key, state: "shut_down", cluster },
    },
    { detailsSchema: link.statusDetailsZ },
  );
  return { name, cluster };
};

const createPolicy = async (
  policy: replication.policy.CreateInput,
): Promise<replication.policy.Policy> => {
  const made = await client.replication.policies.create(policy);
  policies.push(made.key);
  return made;
};

const retrievePolicy = async ({
  key,
}: replication.policy.Policy): Promise<replication.policy.Policy> =>
  await client.replication.policies.retrieve({ key });

const ALL: replication.Samples = { type: "all" };

const allOf = (core: string): replication.policy.Source => ({
  core,
  everything: true,
  targets: [],
  except: [],
});

const renderPolicies = async (): Promise<void> => {
  const connected = await client.connect();
  assert(connected.variant !== "error");
  const connectionStatus = {
    ...connected,
    details: { ...connected.details, coreName: "Office" },
  };
  const { wrapper } = await createConsoleWrapper({ client, connectionStatus });
  render(
    <div style={{ width: 1400, height: 800 }}>
      <Cluster.Replication.Policies />
      <Modals.Stack />
    </div>,
    { wrapper },
  );
};

/** Finds the line that names a Core in "From", as each policy here has another one. */
const findLineFrom = async (name: string): Promise<HTMLElement> => {
  const cell = await screen.findByText(name);
  const line = cell.closest<HTMLElement>("[role='option']");
  assert(line != null, `${name} is in no line`);
  return line;
};

describe("Cluster.Replication.Policies", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
  });

  afterEach(async () => {
    // Unmount first, or the page would watch the deletions below.
    cleanup();
    await client.replication.policies.delete(policies.splice(0));
    await deleteMade(client, names.splice(0));
  });

  it("should say what a policy copies, from where, and why it does not go on", async () => {
    const { name, cluster } = await createShutDown();
    await createPolicy({ every: false, cores: [allOf(cluster)], samples: ALL });
    await renderPolicies();
    const line = within(await findLineFrom(name));
    line.getByText("Everything");
    line.getByText("Office");
    line.getByText("Every sample");
    await line.findByText("Shut down");
  });

  it("should say that the Core of a policy has no link any more", async () => {
    await createPolicy({ every: false, cores: [allOf(uuid.create())], samples: ALL });
    await renderPolicies();
    const line = within(await findLineFrom("Unknown Core"));
    await line.findByText("Not linked to Office");
  });

  it("should follow a policy that somebody else makes and deletes", async () => {
    const { name, cluster } = await createShutDown();
    await renderPolicies();
    const made = await createPolicy({
      every: false,
      cores: [allOf(cluster)],
      samples: ALL,
    });
    await findLineFrom(name);
    await client.replication.policies.delete(made.key);
    await waitFor(() => expect(screen.queryByText(name)).toBeNull());
  });

  it("should delete a policy once a person confirms it", async () => {
    const { name, cluster } = await createShutDown();
    const made = await createPolicy({
      every: false,
      cores: [allOf(cluster)],
      samples: ALL,
    });
    await renderPolicies();
    await findLineFrom(name);
    await openContextMenu(name);
    await clickAndSettle("Delete");
    await screen.findByText(/samples that are already copied stay/);
    expect((await retrievePolicy(made)).key).toBe(made.key);
    fireEvent.click(findButton("Delete"));
    await waitFor(() => expect(screen.queryByText(name)).toBeNull());
    await expect(retrievePolicy(made)).rejects.toThrow(/not found/);
  });

  it("should open a policy and store that every Core sends", async () => {
    const { name, cluster } = await createShutDown();
    const made = await createPolicy({
      every: false,
      cores: [allOf(cluster)],
      samples: ALL,
    });
    await renderPolicies();
    fireEvent.click(await findLineFrom(name));
    const dialog = within(await screen.findByRole("dialog"));
    // The Core is away, so the dialog says what it keeps.
    await dialog.findByText("Shut down. It sends everything.");
    fireEvent.click(dialog.getByRole("button", { name: "From" }));
    fireEvent.click(await screen.findByRole("option", { name: "Every Core" }));
    const save = findButton("Save");
    await waitFor(() => expect(save.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(save);
    await waitFor(async () => {
      const { every, cores } = await retrievePolicy(made);
      expect({ every, cores }).toEqual({ every: true, cores: [] });
    });
  });

  it("should not change a policy with the second click of a double click", async () => {
    const { name, cluster } = await createShutDown();
    await createPolicy({ every: false, cores: [allOf(cluster)], samples: ALL });
    await renderPolicies();
    fireEvent.click(await findLineFrom(name), { detail: 1 });
    const fewer = await screen.findByRole("button", { name: "Fewer samples" });
    fireEvent.mouseDown(fewer, { detail: 2 });
    fireEvent.click(fewer, { detail: 2 });
    expect(screen.queryByText("Sample rate")).toBeNull();
    fireEvent.mouseDown(fewer, { detail: 1 });
    fireEvent.click(fewer, { detail: 1 });
    await screen.findByText("Sample rate");
  });

  it("should refuse to save what another policy already copies", async () => {
    const [taken, other] = [await createShutDown(), await createShutDown()];
    for (const { cluster } of [taken, other])
      await createPolicy({ every: false, cores: [allOf(cluster)], samples: ALL });
    await renderPolicies();
    fireEvent.click(await findLineFrom(other.name));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.click(dialog.getByRole("button", { name: "From" }));
    fireEvent.click(await screen.findByRole("option", { name: "Every Core" }));
    await dialog.findByText("Another policy already copies everything");
    expect(findButton("Save").getAttribute("aria-disabled")).toBe("true");
  });
});
