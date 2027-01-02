// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { box } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Cluster } from "@/feature/cluster";
import {
  createIdleLink,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { createConsoleWrapper, resizePage } from "@/testutil";

const client = createTestClient();

const names: string[] = [];
const tasks: task.Key[] = [];

const createIdle = async (): Promise<link.Link> => {
  const name = uniqueName("Central");
  names.push(name);
  return await createIdleLink(client, name);
};

const createLive = async (): Promise<link.Link> => {
  const name = uniqueName("Turbine hall");
  names.push(name);
  return await createLinkToItself(client, name);
};

const renderTopology = async (): Promise<void> => {
  const connected = await client.connect();
  assert(connected.variant !== "error");
  const connectionStatus = {
    ...connected,
    details: { ...connected.details, coreName: "Engine" },
  };
  const { wrapper } = await createConsoleWrapper({ client, connectionStatus });
  render(<Cluster.Topology />, { wrapper });
};

const findCore = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: new RegExp(`^${name}`) });

const findLink = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: new RegExp(`^Engine to ${name}:`) });

const findPanel = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("complementary", { name });

/** Reads values again and again until two frames in a row agree. */
const settled = async (read: () => string[]): Promise<string[]> => {
  let last = read();
  await waitFor(() => {
    const now = read();
    const isStill = now.every((value, i) => value === last[i]);
    last = now;
    if (!isStill) throw new Error("the Cores still move");
  });
  return last;
};

describe("Cluster.Topology", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
  });

  beforeEach(async () => await resizePage(1400, 900));

  afterEach(async () => {
    // Unmount first, or the page would watch the deletions below.
    cleanup();
    await client.tasks.delete(tasks.splice(0));
    await deleteMade(client, names.splice(0));
  });

  it("should mark a link that is down, and say since when its Core is away", async () => {
    const { name } = await createIdle();
    await renderTopology();
    const core = within(await findCore(name));
    await core.findByText("Not connected");
    core.getByText(/^Since \d\d:\d\d/);
    within(await findLink(name)).getByText("Link down");
  });

  it("should not mark a link that is up", async () => {
    const { name } = await createLive();
    await renderTopology();
    await screen.findByRole("button", { name: `Engine to ${name}: Connected` });
    expect(within(await findLink(name)).queryByText("Link down")).toBeNull();
    expect(within(await findCore(name)).queryByText("Not connected")).toBeNull();
  });

  it("should show a failed task of a linked Core", async () => {
    const { key, name } = await createLive();
    const made = await client.tasks.create({
      name: uniqueName("Backup"),
      type: link.backup.TASK_TYPE,
      config: link.backup.taskConfigZ.parse({ link: key }),
    });
    tasks.push(made.key);
    await client.statuses.set({
      key: `task:${made.key}`,
      owner: task.resourceID(made.key),
      name: made.name,
      variant: "error",
      message: "Device is gone",
      details: { running: false },
    });
    await renderTopology();
    const core = await findCore(name);
    await within(core).findByText(/^\d+ tasks? failed$/);
    fireEvent.click(core);
    const panel = within(await findPanel(name));
    await panel.findByText(`${made.name}: Device is gone`);
  });

  it("should open the facts of a link from those of its Core", async () => {
    const { name } = await createIdle();
    await renderTopology();
    fireEvent.click(await findCore(name));
    const panel = within(await findPanel(name));
    panel.getByText("central.example.com");
    fireEvent.click(panel.getByRole("button", { name: /^Engine/ }));
    await findPanel(`Engine to ${name}`);
    expect(screen.queryByRole("complementary", { name })).toBeNull();
  });

  it("should open a link from the keyboard, and close it with Escape", async () => {
    const { name } = await createIdle();
    await renderTopology();
    const line = await findLink(name);
    line.focus();
    fireEvent.keyDown(line, { key: "Enter" });
    await findPanel(`Engine to ${name}`);
    fireEvent.keyDown(line, { key: "Escape" });
    expect(screen.queryByRole("complementary")).toBeNull();
  });

  it("should close with Escape a link that the panel opened", async () => {
    const { name } = await createIdle();
    await renderTopology();
    fireEvent.click(await findCore(name));
    const line = within(await findPanel(name)).getByRole("button", { name: /^Engine/ });
    line.focus();
    fireEvent.click(line);
    await findPanel(`Engine to ${name}`);
    assert(document.activeElement != null);
    fireEvent.keyDown(document.activeElement, { key: "Escape" });
    expect(screen.queryByRole("complementary")).toBeNull();
  });

  it("should close the panel when its Core is unlinked", async () => {
    const { key, name } = await createIdle();
    await renderTopology();
    fireEvent.click(await findCore(name));
    await findPanel(name);
    await client.links.delete(key);
    await waitFor(() => expect(screen.queryByRole("complementary")).toBeNull());
    expect(screen.queryByRole("button", { name: new RegExp(`^${name}`) })).toBeNull();
  });

  it("should move no Core when one is cut off or comes back", async () => {
    const { key, name, route } = await createLive();
    await Promise.all([createIdle(), createIdle()]);
    await renderTopology();
    await screen.findByRole("button", { name: `Engine to ${name}: Connected` });
    const cores = await Promise.all(names.map(findCore));
    const places = (): string[] =>
      cores.map((core) => JSON.stringify(box.center(box.construct(core))));
    const before = await settled(places);
    assert(route.type === "dial");
    // Nothing listens there, so the link drops.
    const address = { host: "127.0.0.1", port: 1 };
    await client.links.dispatch(
      key,
      link.set({ path: ["route"], value: { ...route, address } }),
    );
    await screen.findByRole("button", { name: `Engine to ${name}: Not connected` });
    expect(await settled(places)).toEqual(before);
    await client.links.dispatch(key, link.set({ path: ["route"], value: route }));
    await screen.findByRole("button", { name: `Engine to ${name}: Connected` });
    expect(await settled(places)).toEqual(before);
  });

  it("should keep the names readable in a small window", async () => {
    await resizePage(700, 560);
    await Promise.all(Array.from({ length: 7 }, createIdle));
    await renderTopology();
    const core = await findCore(names[0]);
    const text = within(core).getByText(names[0]);
    const tiny = getComputedStyle(core).getPropertyValue("--pluto-tiny-size");
    const probe = document.createElement("div");
    probe.style.width = `calc(${tiny})`;
    document.body.appendChild(probe);
    const least = probe.getBoundingClientRect().width;
    probe.remove();
    const scale = core.getBoundingClientRect().width / core.offsetWidth;
    await waitFor(() =>
      expect(parseFloat(getComputedStyle(text).fontSize) * scale).toBeGreaterThan(
        least - 0.1,
      ),
    );
  });

  it("should keep many Cores apart and inside the picture", async () => {
    await Promise.all(Array.from({ length: 14 }, createIdle));
    await renderTopology();
    const cores = await Promise.all([
      findCore("Engine(?! to)"),
      ...names.map(findCore),
    ]);
    const width = window.innerWidth;
    await waitFor(() => {
      const boxes = cores.map((core) => box.construct(core));
      boxes.forEach((a, i) => {
        expect(box.left(a)).toBeGreaterThanOrEqual(0);
        expect(box.right(a)).toBeLessThanOrEqual(width);
        boxes.slice(i + 1).forEach((b) => {
          const x = box.center(a).x - box.center(b).x;
          const y = box.center(a).y - box.center(b).y;
          expect(Math.hypot(x, y)).toBeGreaterThanOrEqual(box.width(a));
        });
      });
    });
  });
});
