// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type Synnax, task, Unreachable } from "@synnaxlabs/client";
import { createRequestHold, createTestClient } from "@synnaxlabs/client/testutil";
import { box, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { CSSProperties } from "react";
import { afterEach, assert, beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Cluster } from "@/feature/cluster";
import {
  createIdleLink,
  createLinkToItself,
  createWaitingLink,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  resizePage,
} from "@/testutil";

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

/** Creates a link to a Core that a person shut down. */
const createShutDown = async (): Promise<link.Link> => {
  const name = uniqueName("Pump room");
  names.push(name);
  const made = await createWaitingLink(client, name);
  // The Core writes this status once, so it keeps the one from here.
  await client.statuses.set(
    {
      ...link.statusZ.parse(made.status),
      message: "Shut down",
      time: TimeStamp.now(),
      details: { link: made.key, state: "shut_down", cluster: uuid.create() },
    },
    { detailsSchema: link.statusDetailsZ },
  );
  return made;
};

/** @returns whether a request goes on to a linked Core. */
const isForLinked = (target: string): boolean => /\/link\/[0-9a-f-]{36}\//.test(target);

const SMALL_HEIGHT = 560;
/** A box smaller than the one that each spec gets, and that scrolls as a page does. */
const SMALL: CSSProperties = {
  display: "flex",
  flexDirection: "column",
  width: 700,
  height: SMALL_HEIGHT,
  overflow: "auto",
};

const renderTopology = async (
  as: Synnax = client,
  style?: CSSProperties,
): Promise<void> => {
  const connected = await as.connect();
  assert(connected.variant !== "error");
  const connectionStatus = {
    ...connected,
    details: { ...connected.details, coreName: "Engine" },
  };
  const { wrapper } = await createConsoleWrapper({ client: as, connectionStatus });
  const topology = <Cluster.Topology />;
  render(style == null ? topology : <div style={style}>{topology}</div>, { wrapper });
};

const findCore = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: new RegExp(`^${name}(?! to )`) });

const findLink = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: new RegExp(`^Engine to ${name}:`) });

const findPanel = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("complementary", { name });

const placesOf = (elements: Element[]): string[] =>
  elements.map((el) => JSON.stringify(box.center(box.construct(el))));

const nextFrame = async (): Promise<number> =>
  await new Promise((resolve) => requestAnimationFrame(resolve));

/** @returns where the names of the Cores are in the first frame that shows them all. */
const firstPlaces = async (names: string[]): Promise<string[]> => {
  let found: Element[] = [];
  while (found.length < names.length) {
    await nextFrame();
    found = names.flatMap((name) => screen.queryAllByText(name));
  }
  return placesOf(found);
};

/** Reads values in each frame until ten in a row agree, as a glide starts slowly. */
const settled = async (read: () => string[]): Promise<string[]> => {
  let last = read();
  for (let still = 0; still < 10; still++) {
    await nextFrame();
    const now = read();
    if (now.some((value, i) => value !== last[i])) still = 0;
    last = now;
  }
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

  it("should say the delay of a link that is up, and none once it is lost", async () => {
    const { key, name, route } = await createLive();
    // The Core measures a new link for a second or two before it knows the delay.
    await expect
      .poll(async () => (await client.links.retrieveTraffic()).map(({ link }) => link))
      .toContain(key);
    await renderTopology();
    const line = within(await findLink(name));
    await line.findByText(/^(<1|\d+) ms$/);
    assert(route.type === "dial");
    const address = { host: "127.0.0.1", port: 1 };
    await client.links.dispatch(
      key,
      link.set({ path: ["route"], value: { ...route, address } }),
    );
    await line.findByText("Link down");
    expect(line.queryByText(/ ms$/)).toBeNull();
  });

  it("should name the Core that reports why a link is down", async () => {
    const { name } = await createIdle();
    await renderTopology();
    fireEvent.click(await findLink(name));
    const panel = within(await findPanel(`Engine to ${name}`));
    await panel.findByText(/Core B/);
    expect(panel.queryByText(/This Core/)).toBeNull();
  });

  it("should show the load of this Core and of a linked one", async () => {
    const { name } = await createLive();
    await renderTopology();
    const shown = ["Engine", name];
    // An open panel has a button with the name of the other Core too.
    const circles = await Promise.all(shown.map(findCore));
    for (const [i, circle] of circles.entries()) {
      await within(circle).findByText(/B\/s$/);
      fireEvent.click(circle);
      const panel = within(await findPanel(shown[i]));
      for (const fact of ["Recording", "Disk", "Memory", "CPU"]) panel.getByText(fact);
    }
  });

  it("should show no load to a person who may not read it", async () => {
    const { name } = await createLive();
    const as = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
    });
    await renderTopology(as);
    fireEvent.click(await findCore("Engine"));
    const panel = within(await findPanel("Engine"));
    await panel.findByRole("button", { name: new RegExp(`^${name}`) });
    expect(panel.queryByText("Memory")).toBeNull();
  });

  it("should say that a linked Core does not answer", async () => {
    const { name } = await createLive();
    const cut = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (isForLinked(ctx.target)) throw new Unreachable();
          return await next(ctx);
        },
      ],
    });
    await renderTopology(cut);
    await within(await findCore(name)).findByText("No answer");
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
    const places = (): string[] => placesOf(cores);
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

  it("should wait with the first picture for the links of a slow Core", async () => {
    const { name: slow } = await createLive();
    const { name: other } = await createShutDown();
    await Promise.all([createIdle(), createIdle()]);
    const hold = createRequestHold(isForLinked);
    hold.engage();
    let isAsked = false;
    const as = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (!isAsked && isForLinked(ctx.target)) setTimeout(hold.release, 300);
          isAsked ||= isForLinked(ctx.target);
          return await hold.middleware(ctx, next);
        },
      ],
    });
    await renderTopology(as);
    const first = await firstPlaces(names);
    // The slow Core holds this link, which turns the picture.
    await screen.findByRole("button", {
      name: new RegExp(`^(${slow} to ${other}|${other} to ${slow}):`),
    });
    expect(
      await settled(() => placesOf(names.map((n) => screen.getByText(n)))),
    ).toEqual(first);
  });

  it("should keep the names readable in a small window", async () => {
    await Promise.all(Array.from({ length: 7 }, createIdle));
    await renderTopology(client, SMALL);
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

  it("should keep the picture and show the panel under it in a small window", async () => {
    await Promise.all(Array.from({ length: 7 }, createIdle));
    await renderTopology(client, SMALL);
    const core = await findCore(names[0]);
    const sizeOf = (): string[] => [core.getBoundingClientRect().width.toFixed(1)];
    const [before] = await settled(sizeOf);
    fireEvent.click(core);
    const panel = await findPanel(names[0]);
    expect(await settled(sizeOf)).toEqual([before]);
    expect(panel.getBoundingClientRect().top).toBeLessThan(SMALL_HEIGHT);
  });

  it("should keep many Cores apart and inside the picture", async () => {
    await Promise.all(Array.from({ length: 14 }, createIdle));
    await renderTopology();
    const cores = await Promise.all([findCore("Engine"), ...names.map(findCore)]);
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

describe("Cluster.TopologyActions", () => {
  it("should open the dialog that links a Core", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <>
        <Cluster.TopologyActions />
        <Modals.Stack />
      </>,
      { wrapper },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Link a Core" }));
    within(await screen.findByRole("dialog")).getByText("Link a Core");
  });

  it("should offer nothing to a user who may only read links", async () => {
    const reader = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
    });
    // The wrapper reads the permissions first, so they hold in the first render.
    const { wrapper } = await createConsoleWrapper({ client: reader });
    render(<Cluster.TopologyActions />, { wrapper });
    expect(screen.queryByRole("button")).toBeNull();
  });
});
