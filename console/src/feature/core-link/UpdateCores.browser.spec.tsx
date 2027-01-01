// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  type connection,
  link,
  LinkReleaseError,
  type rack,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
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
import { page as browserPage } from "vitest/browser";

import { CoreLink } from "@/feature/core-link";
import { hideOtherProblems, showOwnLinks } from "@/feature/core-link/testutil";
import { Version } from "@/feature/version";
import {
  createIdleLink,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const names: string[] = [];

const OLD = "0.1.0";
const NEW = "0.2.0";
const STARTED = "1790014509000000000";

const rackKeys: rack.Key[] = [];

/** What the pages of a spec asked through their links, and have no answer to. */
const asked = new Set<Promise<Response>>();

/**
 * Deletes the links of the pages that ended, once each question through them has its
 * answer. A page that still reads the channels of a deleted link reports an error.
 */
const deleteLinks = async (): Promise<void> => {
  while (asked.size > 0) await Promise.allSettled(asked);
  vi.restoreAllMocks();
  await deleteMade(client, names.splice(0));
};

const createDriver = async (
  overrides: Partial<ScriptedDriver> = {},
): Promise<ScriptedDriver> => {
  const { key } = await client.racks.create({ name: "Rig Driver" });
  rackKeys.push(key);
  return { key, version: OLD, ...overrides };
};

const json = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), {
    status,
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
  /** What its answers about its service wait for. */
  wait?: Promise<void>;
  update?: object;
  /** The releases that it was asked for. */
  asked: string[];
  driver?: ScriptedDriver;
}

/** A Driver that is on, with one task that runs. */
interface ScriptedDriver {
  /** A rack of the test Core. */
  key: rack.Key;
  version: string;
  /** Whether the person may not read its update. */
  isDenied?: boolean;
  /** Whether the link to its Core passes no update of it, as between two minors. */
  isHeld?: () => boolean;
}

const TASK = "0f3b7c55-8f0f-4d2e-9d0b-0a3f1f0f7c11";

/** Answers for the Driver of a Core, or returns null for any other call. */
const answerDriver = (
  { driver, version }: Scripted,
  path: string,
  body: string,
): Response | null => {
  if (driver == null || !body.includes(driver.key.toString())) return null;
  if (path.endsWith("/rack/update/retrieve")) {
    if (driver.isDenied === true)
      return json(errors.encode(new AccessDeniedError("no")), 400);
    if (driver.isHeld?.() === true)
      return json(errors.encode(new LinkReleaseError("another release")), 400);
    const check = {
      version: driver.version,
      platform: "linux",
      instance: TASK,
      updatable: true,
      stopping: false,
    };
    return json({ state: { version, waiting: false, check } });
  }
  if (path.endsWith("/rack/update/request")) {
    driver.version = version;
    return json({});
  }
  if (path.endsWith("/task/retrieve") && body.includes("rack")) {
    const status = {
      key: TASK,
      variant: "success",
      message: "Running",
      time: STARTED,
      details: { task: TASK, running: true },
    };
    return json({
      tasks: [{ key: TASK, name: "Load cells", type: "ni_read", config: {}, status }],
    });
  }
  return null;
};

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

/** A page that the Core of the Console served, behind the guard of its version. */
interface Page {
  reload: () => void;
}

/**
 * Links the test Core to itself, and answers for the service of each side. The linked
 * side names no cluster, so it counts as another Core.
 */
const renderCores = async (
  here: Scripted,
  there: Scripted,
  newest: Promise<string> = Promise.resolve(NEW),
  page?: Page,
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
  showOwnLinks(client, names);
  const real = globalThis.fetch;
  let isGone = false;
  let isHeld = false;
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const [path] = url.split("?");
    if (path.endsWith("/releases/core/latest.json"))
      return json({ version: await newest });
    const core = path.includes(`/link/${key}/`) ? there : here;
    if (isGone && path.endsWith("/installation/retrieve")) {
      isHeld = true;
      return await new Promise<Response>(() => {});
    }
    if (path.endsWith("/installation/retrieve")) {
      await core.wait;
      return answerInfo(core);
    }
    if (/\/(rack|task)\//.test(path)) {
      const body = await new Request(input, init).clone().text();
      const answer = answerDriver(core, path, body);
      if (answer != null) return answer;
    }
    if (path.endsWith("/installation/update")) {
      const body = (await new Request(input, init).json()) as { version: string };
      return requestUpdate(core, body.version);
    }
    const isLinks = path.endsWith("/link/retrieve");
    if (isLinks && core.hidesLinks) return new Response("", { status: 400 });
    const request = real(input, init);
    if (path.includes(`/link/${key}/`)) {
      asked.add(request);
      const forget = (): boolean => asked.delete(request);
      request.then(forget, forget);
    }
    const res = await request;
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
  const connectionStatus: connection.Status = {
    ...connected,
    details: { ...connected.details, coreName: "Central", nodeVersion: here.version },
  };
  const { hostname, port, origin } = window.location;
  const core = createCore("Central", { host: hostname, port: Number(port) });
  const { wrapper } = await createConsoleWrapper({
    client,
    connectionStatus,
    preloadedState: page == null ? undefined : createCoreState([core], core.key),
  });
  let modals: Modals.Store | undefined;
  const Probe = (): null => {
    modals = Modals.useStore("Probe");
    return null;
  };
  const settings = <CoreLink.Cores service={null} />;
  const draw = (status: connection.Status): ReactElement => (
    <Synnax.TestProvider client={client} status={status}>
      <Probe />
      {page == null ? (
        settings
      ) : (
        <Version.Guard location={{ origin, reload: page.reload }}>
          {settings}
        </Version.Guard>
      )}
      <Modals.Stack />
    </Synnax.TestProvider>
  );
  const { rerender } = render(draw(connectionStatus), { wrapper });
  await screen.findByRole("option", { name });
  const isShown = (): boolean => modals?.isShowing(link.resourceID(key)) === true;
  /** Tells the Console that its Core came back with a release of another minor. */
  const comeBack = (nodeVersion: string): void => {
    const details = { ...connectionStatus.details, nodeVersion };
    rerender(
      draw({
        ...connectionStatus,
        details: { ...details, clientServerCompatible: false },
      }),
    );
  };
  /** Ends the page, as a load does: nothing that it waits for comes any more. */
  const leave = async (): Promise<void> => {
    cleanup();
    isGone = true;
    await waitFor(() => expect(isHeld).toBe(true), { timeout: 5000 });
    await deleteLinks();
  };
  return { name, isShown, comeBack, leave };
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
    await deleteLinks();
    await client.racks.delete(rackKeys.splice(0));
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
    // The Core writes this status too, until it knows that nothing answers.
    const status = await vi.waitFor(async () => {
      const { status } = await client.links.retrieve({ key, includeStatus: true });
      assert(status?.details.state === "disconnected");
      return status;
    });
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

  it("should draw as high with a plan that comes late as with one at once", async () => {
    const { innerWidth, innerHeight } = window;
    await browserPage.viewport(1440, 900);
    onTestFinished(async () => await browserPage.viewport(innerWidth, innerHeight));
    const here = createScripted();
    await renderCores(here, createScripted());
    // The element with the role fills the window, and the modal draws in it.
    const measureTop = (dialog: HTMLElement): number => {
      const modal = within(dialog)
        .getByText(/^Update your Cores/)
        .closest(".lyra--modal");
      assert(modal != null);
      return modal.getBoundingClientRect().top;
    };
    const atOnce = await openUpdate();
    // At rest a modal draws at 15% of the window, where a long plan does not fit.
    await waitFor(() => expect(measureTop(atOnce)).toBeLessThan(90));
    const top = measureTop(atOnce);
    fireEvent.click(screen.getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    let answer: () => void = () => {};
    here.wait = new Promise((resolve) => (answer = resolve));
    fireEvent.click(screen.getByRole("button", { name: "Update Cores" }));
    const late = await screen.findByRole("dialog");
    within(late).getByText("Reading each Core");
    answer();
    await within(late).findByRole("group", { name: "Cores to update" });
    await waitFor(() => expect(measureTop(late)).toBeCloseTo(top, 0));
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

  it("should update a Driver that is left, and then offer no update", async () => {
    const driver = await createDriver();
    const { name } = await renderCores(
      createScripted({ version: NEW }),
      createScripted({ version: NEW, driver }),
    );
    const dialog = within(await openUpdate());
    dialog.getByRole("checkbox", { name: `${name} v${NEW}` });
    expect(dialog.getAllByRole("checkbox")).toHaveLength(1);
    dialog.getByText(
      "It has this release. Its Drivers update. The Driver Rig Driver stops Load cells.",
    );
    fireEvent.click(findButton(`Update ${name}`));
    await dialog.findByText(
      `Every Core in this update has v${NEW}`,
      {},
      { timeout: 15_000 },
    );
    expect(driver.version).toBe(NEW);
  });

  it("should say when a Driver behind a link stops its tasks", async () => {
    await renderCores(
      createScripted(),
      createScripted({ driver: await createDriver() }),
    );
    const dialog = within(await openUpdate());
    dialog.getByText(
      /After Core B is back, the Driver Rig Driver updates and stops Load cells\.$/,
    );
    fireEvent.click(dialog.getByRole("checkbox", { name: /^Core B / }));
    dialog.getByText(
      /The Driver Rig Driver keeps its release until Core B has this one too\.$/,
    );
  });

  it("should update the Drivers that are left after the page loads again", async () => {
    const here = createScripted({ hangs: true });
    const there = createScripted();
    const driver = await createDriver({ isHeld: () => here.version !== there.version });
    there.driver = driver;
    const reload = vi.fn();
    const { comeBack, leave } = await renderCores(here, there, undefined, { reload });
    const dialog = await openUpdate();
    within(dialog).getByText(
      "This page loads again when Core B is back. To update the Drivers that are left, choose Update Cores again.",
    );
    fireEvent.click(findButton("Update 2 Cores"));
    await waitFor(() => expect(here.asked).toEqual([NEW]));
    expect(there.version).toBe(NEW);
    expect(reload).not.toHaveBeenCalled();
    comeBack(NEW);
    await waitFor(() => expect(reload).toHaveBeenCalledOnce());
    await leave();
    here.version = NEW;
    here.update = undefined;
    here.hangs = false;
    expect(driver.version).toBe(OLD);

    await renderCores(here, there, undefined, { reload });
    const again = await openUpdate();
    expect(within(again).queryByText(/This page loads again/)).toBeNull();
    fireEvent.click(
      await within(again).findByRole("button", { name: /^Update Turbines/ }),
    );
    await waitFor(() => expect(driver.version).toBe(NEW), { timeout: 5000 });
    expect(here.asked).toEqual([NEW]);
  });

  it("should not say that a page from elsewhere loads again", async () => {
    await renderCores(createScripted(), createScripted());
    expect(within(await openUpdate()).queryByText(/This page loads again/)).toBeNull();
  });

  it("should say once which Cores have Drivers that cannot be read", async () => {
    const { name } = await renderCores(
      createScripted(),
      createScripted({ driver: await createDriver({ isDenied: true }) }),
    );
    within(await openUpdate()).getByText(
      `The Drivers of ${name} cannot be read from here.`,
    );
  });

  it("should stop before a Core where something started after the check", async () => {
    const there = createScripted();
    const { name } = await renderCores(createScripted(), there);
    const dialog = within(await openUpdate());
    there.activities = [
      { type: "task", name: "Pressures", started: STARTED, auto_start: true },
    ];
    fireEvent.click(findButton("Update 2 Cores"));
    await dialog.findByText(`The update stopped at ${name}`);
    dialog.getByText("Something started after the check");
    dialog.getByText(/The update would also stop Pressures\.$/);
    expect(there.asked).toEqual([]);
    fireEvent.click(findButton("Check again"));
    await dialog.findByText(/^The update stops Pressures until the Core is back\./);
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
    dialog.getByText(
      `It stops once ${name} is done. Keep this window open until then.`,
    );
    fireEvent.keyDown(document.body, { key: "Escape" });
    there.version = NEW;
    await dialog.findByText("The update stopped before Core B");
    dialog.getByText(`Has v${NEW}`);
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
