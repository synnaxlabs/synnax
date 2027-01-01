// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { CoreLink } from "@/feature/core-link";
import { hideOtherProblems } from "@/feature/core-link/testutil";
import {
  createIdleLink,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const names: string[] = [];

const OLD = "0.1.0";
const NEW = "0.2.0";
const STARTED = "1790014509000000000";

const json = (body: unknown): Response =>
  new Response(JSON.stringify(body), {
    headers: { "Content-Type": "application/json" },
  });

interface LinksAnswer {
  links?: {
    name: string;
    status?: { details?: { cluster?: string; version?: string } };
  }[];
}

/** A Core that runs as a service, which no test Core does. */
interface Scripted {
  version: string;
  activities?: object[];
  updateBlocks?: string[];
  /** Whether an update of it fails. */
  fails?: boolean;
  /** Whether an update of it goes on forever. */
  hangs?: boolean;
  /** Whether its links cannot be read, as over a link between two minor releases. */
  hidesLinks?: boolean;
  update?: object;
  /** The releases that it was asked for. */
  asked: string[];
}

const createScripted = (overrides: Partial<Scripted> = {}): Scripted => ({
  version: OLD,
  asked: [],
  ...overrides,
});

const answerInfo = (core: Scripted): Response =>
  json({
    installation: {
      state: {
        version: core.version,
        data: "/var/lib/synnax",
        phase: "running",
        step: "serve",
        process: 412,
        started: STARTED,
        updated: STARTED,
        addresses: [],
        activities: core.activities ?? [],
        disk_full: false,
      },
      update: core.update,
      update_blocks: core.updateBlocks ?? [],
    },
  });

const requestUpdate = (core: Scripted, version: string): Response => {
  core.asked.push(version);
  if (!core.fails && !core.hangs) core.version = version;
  else
    core.update = {
      from: core.version,
      to: version,
      phase: core.fails ? "failed" : "running",
      step: "install",
      error: core.fails ? "no space left" : undefined,
      when_idle: false,
      undo: false,
      refused: false,
      process: 511,
      started: STARTED,
      updated: STARTED,
    };
  return json({});
};

/** Hides the links that other spec files make on the test Core. */
const showOwnLinks = async (): Promise<void> => {
  const made = await client.links.retrieve({ where: { name: { in: names } } });
  const key = { in: made.map(({ key }) => key) };
  const { links } = client;
  const retrieve = links.retrieve.bind(links) as (params: object) => Promise<never>;
  const watch = links.watch.bind(links) as (params: object) => never;
  const narrow = (params: object = {}): object =>
    "key" in params || "name" in params ? params : { ...params, where: { key } };
  vi.spyOn(links, "retrieve").mockImplementation((params) => retrieve(narrow(params)));
  vi.spyOn(links, "watch").mockImplementation((params) => watch(narrow(params)));
};

/**
 * Links the test Core to itself, and answers for the service of each side. The linked
 * side names no cluster, so it counts as another Core.
 */
const renderCores = async (
  here: Scripted,
  there: Scripted,
  newest: Promise<string> = Promise.resolve(NEW),
) => {
  const connected = await client.connect();
  assert(connected.variant !== "error");
  const name = uniqueName("Turbines");
  names.push(name);
  const { key } = await createLinkToItself(client, name);
  await waitFor(async () => {
    const { status } = await client.links.retrieve({ key, includeStatus: true });
    expect(status?.details.state).toBe("connected");
  });
  await showOwnLinks();
  const real = globalThis.fetch;
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const [path] = url.split("?");
    if (path.endsWith("/releases/core/latest.json"))
      return json({ version: await newest });
    const core = path.includes(`/link/${key}/`) ? there : here;
    if (path.endsWith("/installation/retrieve")) return answerInfo(core);
    if (path.endsWith("/installation/update")) {
      const body = (await new Request(input, init).json()) as { version: string };
      return requestUpdate(core, body.version);
    }
    const isLinks = path.endsWith("/link/retrieve");
    if (isLinks && core.hidesLinks) return new Response("", { status: 400 });
    const res = await real(input, init);
    if (!isLinks) return res;
    const { links, ...rest } = (await res.json()) as LinksAnswer;
    links?.forEach(({ status }) => {
      if (status?.details == null) return;
      delete status.details.cluster;
      status.details.version = there.version;
    });
    // The linked side has the links of every other spec file too.
    const isThere = path.includes(`/link/${key}/`);
    return json({ ...rest, links: isThere ? [] : links });
  });
  const { wrapper } = await createConsoleWrapper({
    client,
    connectionStatus: {
      ...connected,
      details: {
        ...connected.details,
        coreName: "Central",
        nodeVersion: here.version,
      },
    },
  });
  let modals: Modals.Store | undefined;
  const Probe = (): null => {
    modals = Modals.useStore("Probe");
    return null;
  };
  render(
    <>
      <Probe />
      <CoreLink.Cores service={null} />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  await screen.findByRole("option", { name });
  const isShown = (): boolean => modals?.isShowing(link.resourceID(key)) === true;
  return { name, isShown };
};

const openUpdate = async (): Promise<HTMLElement> => {
  fireEvent.click(await screen.findByRole("button", { name: "Update Cores" }));
  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByRole("group", { name: "Cores to update" });
  return dialog;
};

describe("the update of every Core", () => {
  beforeEach(() => hideOtherProblems());

  beforeAll(async () => {
    await client.core.rename("Core B");
  });

  afterEach(async () => {
    cleanup();
    vi.restoreAllMocks();
    await deleteMade(client, names.splice(0));
  });

  it("should offer no update while every Core has the release", async () => {
    const { name } = await renderCores(
      createScripted({ version: NEW }),
      createScripted({ version: NEW }),
    );
    const line = await screen.findByRole("option", { name });
    await within(line).findByText("Connected");
    expect(screen.queryByRole("button", { name: "Update Cores" })).toBeNull();
  });

  it("should offer the newest release only, also while its check takes long", async () => {
    let answer: (version: string) => void = () => {};
    const newest = new Promise<string>((resolve) => (answer = resolve));
    // Every release of the linked Core is older than this one.
    const { name } = await renderCores(
      createScripted({ version: "998.0.0" }),
      createScripted(),
      newest,
    );
    await within(screen.getByRole("option", { name })).findByText(/^v\d/);
    expect(screen.queryByRole("button", { name: "Update Cores" })).toBeNull();
    answer("999.0.0");
    within(await openUpdate()).getByText("Update your Cores to v999.0.0?");
  });

  it("should offer the update in the details of a Core that needs one", async () => {
    const { key, name } = await createIdleLink(client, uniqueName("Valves"));
    names.push(name);
    const { status } = await client.links.retrieve({ key, includeStatus: true });
    assert(status != null);
    await client.statuses.set({
      ...status,
      variant: "warning",
      message: "Needs an update",
      details: { ...status.details, state: "other_release", version: "0.0.5" },
    });
    await renderCores(createScripted(), createScripted());
    const line = await screen.findByRole("option", { name });
    await within(line).findByText("Needs an update");
    fireEvent.click(line);
    const details = within(await screen.findByLabelText(`${name} details`));
    fireEvent.click(await details.findByRole("button", { name: "Update Cores" }));
    await screen.findByText(`Update your Cores to v${NEW}?`);
  });

  it("should list this Core last, with what the update interrupts", async () => {
    const activities = [
      { type: "task", name: "Load cells", started: STARTED, auto_start: false },
      { type: "task", name: "Pressures", started: STARTED, auto_start: true },
      { type: "task", name: "Back up Valves", started: STARTED, auto_start: true },
    ];
    const { name } = await renderCores(
      createScripted({ updateBlocks: ["setting_off"] }),
      createScripted({ activities }),
    );
    const dialog = within(await openUpdate());
    const [first, last] = dialog.getAllByRole<HTMLInputElement>("checkbox");
    expect(first).toBe(
      dialog.getByRole("checkbox", { name: `${name} v${OLD} to v${NEW}` }),
    );
    expect(first.checked).toBe(true);
    dialog.getByText(
      "The update stops Load cells, Pressures, and Back up Valves until the Core is back. After that, one task stays stopped until someone starts it.",
    );
    expect(last).toBe(dialog.getByRole("checkbox", { name: `Core B v${OLD}` }));
    expect(last.disabled).toBe(true);
    expect(last.checked).toBe(false);
    dialog.getByText(/^Its updates from the Console are off\./);
  });

  it.each([
    ["say", "updates", OLD, 1],
    ["not say", "has the release", NEW, 0],
  ])(
    "should %s that Cores can be missing behind one that %s",
    async (_, __, version, count) => {
      await renderCores(
        createScripted(),
        createScripted({ version, hidesLinks: true }),
      );
      const dialog = within(await openUpdate());
      expect(dialog.getAllByRole("checkbox")).toHaveLength(2);
      expect(
        dialog.queryAllByText(/Cores that only it links to can be missing here\.$/),
      ).toHaveLength(count);
    },
  );

  it("should update the linked Core first and this one last", async () => {
    const here = createScripted();
    const there = createScripted();
    await renderCores(here, there);
    const order: string[] = [];
    here.asked.push = (v) => order.push(`here ${v}`);
    there.asked.push = (v) => order.push(`there ${v}`);
    const dialog = await openUpdate();
    fireEvent.click(findButton("Update 2 Cores"));
    await within(dialog).findByText(
      `Every Core in this update has v${NEW}`,
      {},
      { timeout: 15_000 },
    );
    expect(order).toEqual([`there ${NEW}`, `here ${NEW}`]);
  });

  it("should stop at the first Core that fails, and say why", async () => {
    const here = createScripted();
    const there = createScripted({ fails: true });
    const { name } = await renderCores(here, there);
    const element = await openUpdate();
    const dialog = within(element);
    await waitFor(() => findButton("Update 2 Cores"));
    const { width } = element.getBoundingClientRect();
    fireEvent.click(findButton("Update 2 Cores"));
    await dialog.findByText(`The update stopped at ${name}`, {}, { timeout: 15_000 });
    expect(element.getBoundingClientRect().width).toBe(width);
    dialog.getByText("Update failed");
    dialog.getByText("It went back to its earlier release. no space left");
    dialog.getByText("Waiting");
    expect(here.asked).toEqual([]);
    const { left } = dialog.getByText(name).getBoundingClientRect();
    for (const text of ["Update failed", /^It went back/, /^The Cores that wait/])
      expect(dialog.getByText(text).getBoundingClientRect().left).toBeLessThan(
        left + 24,
      );
    there.fails = false;
    fireEvent.click(findButton("Check again"));
    await waitFor(() => findButton("Update 2 Cores"));
  });

  it("should leave out a Core that the person unchecks", async () => {
    const here = createScripted();
    const there = createScripted();
    await renderCores(here, there);
    const dialog = within(await openUpdate());
    fireEvent.click(dialog.getAllByRole("checkbox")[0]);
    fireEvent.click(findButton("Update Core B"));
    await dialog.findByText(
      `Every Core in this update has v${NEW}`,
      {},
      { timeout: 15_000 },
    );
    expect(there.asked).toEqual([]);
    expect(here.asked).toEqual([NEW]);
  });

  it("should start no other Core after a stop, and stay open until then", async () => {
    const here = createScripted();
    const there = createScripted({ hangs: true });
    const { name, isShown } = await renderCores(here, there);
    const dialog = within(await openUpdate());
    expect(isShown()).toBe(false);
    fireEvent.click(findButton("Update 2 Cores"));
    await dialog.findByText("Installing");
    expect(isShown()).toBe(true);
    fireEvent.keyDown(document.body, { key: "Escape" });
    dialog.getByText("Installing");
    fireEvent.click(findButton("Stop after this Core"));
    await dialog.findByText(`${name} finishes its update by itself`);
    expect(here.asked).toEqual([]);
    expect(isShown()).toBe(true);
    fireEvent.keyDown(document.body, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(isShown()).toBe(false);
  });

  it("should offer no stop while the last Core updates", async () => {
    const here = createScripted({ hangs: true });
    const there = createScripted();
    await renderCores(here, there);
    const dialog = within(await openUpdate());
    fireEvent.click(findButton("Update 2 Cores"));
    await dialog.findByText("Installing", {}, { timeout: 15_000 });
    await waitFor(() => expect(here.asked).toEqual([NEW]));
    expect(findButton("Stop after this Core").ariaDisabled).toBe("true");
  });
});
