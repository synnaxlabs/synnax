// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AccessDeniedError, connection } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Panel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Core } from "@/feature/core";
import { answerAsService, createInfo, json } from "@/feature/core/testutil";
import { Core as PlatformCore } from "@/platform/core";
import { createLinkToItself, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";
import {
  captureBrowserDownloads,
  renderWithStatus,
  type StatusHarness,
} from "@/testutil";

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

/** Longer than the wait between two reads, in milliseconds. */
const READ_AGAIN = 6_000;

const PANEL = uuid.create();
const TAB = uuid.create();
const OTHER_TAB = uuid.create();

/** @param tabKey - The tab that holds the page. None by default. */
const renderService = async (tabKey?: string): Promise<StatusHarness> => {
  let page = <Core.Service />;
  if (tabKey != null)
    page = <Panel.TabScope.Provider value={tabKey}>{page}</Panel.TabScope.Provider>;
  return await renderWithStatus(
    <>
      {page}
      <Modals.Stack />
    </>,
    { client: createTestClient(), status: CONNECTED },
  );
};

/** Makes the tab the only one that the window shows. */
const showTab = ({ store }: StatusHarness, tabKey: string): void =>
  act(() => {
    store.dispatch(Session.Panel.select({ key: PANEL }));
    store.dispatch(
      Session.Panel.internalSelectTab({
        key: PANEL,
        tabKey,
        otherTabKeys: [TAB, OTHER_TAB],
      }),
    );
  });

/** Drops the connection for a moment, so the Console reads from the Core again. */
const reconnect = ({ setStatus }: StatusHarness): void => {
  act(() => setStatus({ ...connection.DEFAULT_STATUS, variant: "loading" }));
  act(() => setStatus(CONNECTED));
};

const openRestart = async (): Promise<HTMLElement> => {
  const restart = await screen.findByRole("button", { name: "Restart" });
  await waitFor(() => expect(restart.getAttribute("aria-disabled")).toBeNull());
  fireEvent.click(restart);
  return await screen.findByRole("dialog");
};

/** Renders the service of a Core that a link named Engine leads to. */
const renderLinkedService = async () => {
  const client = createTestClient();
  const there = createTestClient();
  await there.connect();
  onTestFinished(async () => await there.close());
  await renderWithStatus(
    <>
      <PlatformCore.ScopeProvider scope={{ client: there, name: "Engine" }}>
        <Core.Service />
      </PlatformCore.ScopeProvider>
      <Modals.Stack />
    </>,
    { client, status: CONNECTED },
  );
  return { client, there };
};

describe("Core.Service", () => {
  afterEach(() => vi.restoreAllMocks());

  it("should show the health of the Core", async () => {
    answerAsService();
    await renderService();
    expect(await screen.findByText("Running")).toBeTruthy();
    expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
    expect(screen.getByText("v0.63.0")).toBeTruthy();
    expect(screen.getByText(/, before the update from v0\.62\.1$/)).toBeTruthy();
  });

  it("should name and restart the linked Core that the page is about", async () => {
    answerAsService();
    const { client, there } = await renderLinkedService();
    const here = vi.spyOn(client.installation, "restart").mockResolvedValue();
    const restart = vi.spyOn(there.installation, "restart").mockResolvedValue();
    const dialog = within(await openRestart());
    expect(dialog.getByText("Restart Engine")).toBeTruthy();
    expect(
      dialog.getByText(/^Interrupt 2 recordings to restart Engine\?$/),
    ).toBeTruthy();
    fireEvent.click(dialog.getByRole("button", { name: "Restart" }));
    await waitFor(() => expect(restart).toHaveBeenCalledOnce());
    expect(here).not.toHaveBeenCalled();
  });

  it("should name and update the linked Core that the page is about", async () => {
    answerAsService({ latest: () => json({ version: "0.64.0" }) });
    const { client, there } = await renderLinkedService();
    const here = vi.spyOn(client.installation, "update").mockResolvedValue();
    const update = vi.spyOn(there.installation, "update").mockResolvedValue();
    fireEvent.click(await screen.findByRole("button", { name: "Update the Core" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("Update Engine")).toBeTruthy();
    expect(dialog.getByText("Update Engine from v0.63.0 to v0.64.0?")).toBeTruthy();
    fireEvent.click(dialog.getByRole("button", { name: "Update now" }));
    await waitFor(() => expect(update).toHaveBeenCalledOnce());
    expect(here).not.toHaveBeenCalled();
  });

  it("should name no version of a backup that no Core recorded one for", async () => {
    answerAsService({
      retrieve: () => json(createInfo({ backupVersion: "before-0.61.0" })),
    });
    await renderService();
    expect(await screen.findByText(/, before the update$/)).toBeTruthy();
  });

  it("should say that a full disk saves nothing until it has room", async () => {
    const { retrieve } = answerAsService({
      retrieve: () => json(createInfo({ diskFull: true })),
    });
    const harness = await renderService();
    expect(await screen.findByText("Data is not being saved")).toBeTruthy();
    expect(screen.getByText(/^The disk that holds/).textContent).toContain(
      "The disk that holds /var/lib/synnax is full.",
    );
    expect(screen.queryByText("Running")).toBeNull();
    const dialog = within(await openRestart());
    const items = dialog.getAllByRole("listitem").map((el) => el.textContent);
    expect(items).toEqual(["Load cellsStays stopped", "Tank pressuresNot saved"]);
    retrieve.mockImplementation(() => json(createInfo()));
    reconnect(harness);
    expect(await screen.findByText("Running")).toBeTruthy();
    expect(screen.queryByText("Data is not being saved")).toBeNull();
    expect(screen.queryByText(/^The disk that holds/)).toBeNull();
    expect(dialog.queryByText("Not saved")).toBeNull();
  });

  it("should not say that the disk is full while it cannot know", async () => {
    answerAsService({ retrieve: () => json(createInfo({ diskFull: true })) });
    const { setStatus } = await renderService();
    expect(await screen.findByText("Data is not being saved")).toBeTruthy();
    act(() => setStatus({ ...connection.DEFAULT_STATUS, variant: "loading" }));
    expect(screen.getByText("Connecting")).toBeTruthy();
    expect(screen.queryByText(/^The disk that holds/)).toBeNull();
  });

  it("should say that the Console lost the Core, and offer no action", async () => {
    answerAsService();
    const { setStatus } = await renderService();
    expect(await screen.findByText("Running")).toBeTruthy();
    act(() => setStatus({ ...connection.DEFAULT_STATUS, variant: "loading" }));
    expect(screen.queryByText("Running")).toBeNull();
    expect(screen.getByText("Connecting")).toBeTruthy();
    for (const name of ["Restart", "Save support file"]) {
      const button = screen.getByRole("button", { name });
      expect(button.getAttribute("aria-disabled")).toBe("true");
    }
  });

  it("should keep the page when a read fails", async () => {
    const { retrieve, retrieveLog } = answerAsService();
    const harness = await renderService();
    expect(await screen.findByText("Running")).toBeTruthy();
    const log = await screen.findByLabelText("Log");
    await waitFor(() => expect(log.textContent).toContain("opened the store"));
    const fail = (): Response => new Response("no file", { status: 500 });
    retrieve.mockClear().mockImplementation(fail);
    retrieveLog.mockClear().mockImplementation(fail);
    reconnect(harness);
    expect(await screen.findByText("Failed to read the log")).toBeTruthy();
    expect(
      await screen.findByText("Failed to read the state of the Core"),
    ).toBeTruthy();
    expect(screen.getByText("Running")).toBeTruthy();
    expect(log.textContent).toContain("opened the store");
  });

  it("should show the free disk", async () => {
    answerAsService({ retrieve: () => json(createInfo({ free: 120e9 })) });
    await renderService();
    expect(await screen.findByText("120 GB")).toBeTruthy();
  });

  it("should ask once for the service of a Core that refuses the role of the link", async () => {
    const client = createTestClient();
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    const name = uniqueName("Bench");
    onTestFinished(async () => {
      cleanup();
      await deleteMade(client, [name]);
    });
    const { key } = await createLinkToItself(client, name, "Engineer");
    await waitFor(async () => {
      const { status } = await client.links.retrieve({ key, includeStatus: true });
      expect(status?.details.state).toBe("connected");
    });
    const there = await client.links.open(key);
    onTestFinished(async () => await there.close());
    const retrieve = vi.spyOn(there.installation, "retrieve");
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    await renderWithStatus(<Core.Service />, { client: there, status: CONNECTED });
    await waitFor(() => expect(retrieve).toHaveBeenCalledOnce());
    await expect(retrieve.mock.results[0].value).rejects.toThrow(AccessDeniedError);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(READ_AGAIN);
    });
    expect(retrieve).toHaveBeenCalledOnce();
    expect(screen.queryByText("Free disk")).toBeNull();
    expect(screen.queryByText("Failed to read the state of the Core")).toBeNull();
  });

  it("should say why it cannot read the state", async () => {
    const { retrieve } = answerAsService({
      retrieve: () => new Response("no file", { status: 500 }),
    });
    const harness = await renderService();
    const message = "Failed to read the state of the Core";
    expect(await screen.findByText(message)).toBeTruthy();
    retrieve.mockImplementation(() => json(createInfo()));
    reconnect(harness);
    expect(await screen.findByText("Running")).toBeTruthy();
    expect(screen.queryByText(message)).toBeNull();
  });

  it("should wait for an answer before it reads again", async () => {
    // The client compares the clock with the one of the Core, so the clock stays real.
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const { promise, resolve } = Promise.withResolvers<Response>();
    const { retrieve } = answerAsService({ retrieve: () => promise });
    await renderService();
    await waitFor(() => expect(retrieve).toHaveBeenCalledOnce());
    retrieve.mockImplementation(() =>
      json(createInfo({ hosts: { host: "test-cell-3" } })),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(READ_AGAIN);
    });
    expect(retrieve).toHaveBeenCalledOnce();
    resolve(json(createInfo()));
    expect(await screen.findByText("test-cell-2:9090")).toBeTruthy();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(READ_AGAIN);
    });
    expect(await screen.findByText("test-cell-3:9090")).toBeTruthy();
    expect(screen.queryByText("test-cell-2:9090")).toBeNull();
  });

  it("should read nothing while its tab is hidden", async () => {
    const { retrieve, retrieveLog } = answerAsService();
    const harness = await renderService(TAB);
    showTab(harness, OTHER_TAB);
    reconnect(harness);
    await act(async () => {});
    expect(retrieve).not.toHaveBeenCalled();
    showTab(harness, TAB);
    expect(await screen.findByText("Running")).toBeTruthy();
    await waitFor(() => expect(retrieveLog).toHaveResolved());
    showTab(harness, OTHER_TAB);
    retrieve.mockClear();
    retrieveLog.mockClear();
    reconnect(harness);
    await act(async () => {});
    expect(retrieve).not.toHaveBeenCalled();
    expect(retrieveLog).not.toHaveBeenCalled();
    expect(screen.getByText("Running")).toBeTruthy();
  });

  it("should show nothing of the last Core after a change of the Core", async () => {
    const { retrieve, retrieveLog } = answerAsService();
    const { setClient } = await renderService();
    expect(await screen.findByText("test-cell-2:9090")).toBeTruthy();
    const log = await screen.findByLabelText("Log");
    await waitFor(() => expect(log.textContent).toContain("opened the store"));
    const { promise, resolve } = Promise.withResolvers<Response>();
    retrieve.mockImplementation(() => promise);
    retrieveLog.mockImplementation(() => new Response("no file", { status: 500 }));
    act(() => setClient(createTestClient()));
    expect(screen.queryByText("test-cell-2:9090")).toBeNull();
    expect(screen.queryByText(/opened the store/)).toBeNull();
    resolve(json(createInfo({ hosts: { host: "test-cell-3" } })));
    expect(await screen.findByText("test-cell-3:9090")).toBeTruthy();
    expect(await screen.findByText("Failed to read the log")).toBeTruthy();
    expect(screen.queryByText(/opened the store/)).toBeNull();
  });

  it("should show the log, and copy it with a header", async () => {
    const writeText = stubClipboardWriteText();
    answerAsService();
    await renderService();
    const log = await screen.findByLabelText("Log");
    await waitFor(() =>
      expect(log.textContent).toMatch(
        /INFO storage opened the store.*ERROR failed to write error=disk full path=\/data$/,
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy logs" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(writeText.mock.calls[0][0]).toMatch(
      /^Synnax Core log\nVersion: 0\.63\.0\nState: Running\nCopied: \S+Z\n\n\S+Z INFO storage opened the store\n/,
    );
  });

  it("should say why it cannot read the log", async () => {
    answerAsService({
      retrieveLog: () => new Response("no file", { status: 500 }),
    });
    await renderService();
    expect(await screen.findByText("Failed to read the log")).toBeTruthy();
  });

  it("should name what a restart interrupts, and first what stays stopped", async () => {
    const { restart } = answerAsService();
    await renderService();
    const dialog = within(await openRestart());
    expect(
      dialog.getByText("Interrupt 2 recordings to restart the Core?"),
    ).toBeTruthy();
    expect(dialog.getByText(/one task stays stopped until someone/)).toBeTruthy();
    const items = dialog.getAllByRole("listitem").map((el) => el.textContent);
    expect(items[0]).toBe("Load cellsStays stopped");
    expect(items[1]).toMatch(/^Tank pressures/);
    expect(restart).not.toHaveBeenCalled();
    fireEvent.click(dialog.getByRole("button", { name: /^Restart/ }));
    await waitFor(() => expect(restart).toHaveBeenCalledOnce());
  });

  it("should ask about the recordings of now, not of the last read", async () => {
    const { retrieve } = answerAsService();
    await renderService();
    await screen.findByText("Running");
    retrieve.mockImplementation(() => json(createInfo({ activities: [] })));
    const dialog = within(await openRestart());
    expect(dialog.getByText("Restart the Core?")).toBeTruthy();
    const { className } = dialog.getByRole("button", { name: /^Restart/ });
    expect(className).toContain("lyra--status-error");
  });

  it("should name a recording that starts while the question is open", async () => {
    const { retrieve } = answerAsService({
      retrieve: () => json(createInfo({ activities: [] })),
    });
    const harness = await renderService();
    const dialog = within(await openRestart());
    expect(dialog.getByText("Restart the Core?")).toBeTruthy();
    retrieve.mockImplementation(() =>
      json(
        createInfo({ activities: [{ type: "writer", name: "Script", started: "1" }] }),
      ),
    );
    reconnect(harness);
    expect(
      await dialog.findByText("Interrupt 1 recording to restart the Core?"),
    ).toBeTruthy();
    expect(dialog.getByRole("listitem").textContent).toMatch(/^Script/);
  });

  it("should not restart the Core on Cancel", async () => {
    const { restart } = answerAsService();
    await renderService();
    const dialog = within(await openRestart());
    fireEvent.click(dialog.getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(restart).not.toHaveBeenCalled();
  });

  it("should save the support file that the Core sends", async () => {
    const { anchors, blobs } = captureBrowserDownloads();
    answerAsService();
    await renderService();
    const save = await screen.findByRole("button", { name: "Save support file" });
    await waitFor(() => expect(save.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(save);
    await waitFor(() => expect(blobs).toHaveLength(1));
    expect(anchors[0].download).toMatch(/^synnax-support-\d{4}-\d\d-\d\d\.zip$/);
    expect(new Uint8Array(await blobs[0].arrayBuffer())).toEqual(
      new Uint8Array([80, 75]),
    );
  });
});
