// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, type installation } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Core } from "@/feature/core";
import {
  answerAsService,
  createInfo,
  createUpdate,
  json,
} from "@/feature/core/testutil";
import { Modals } from "@/platform/modals";
import { renderWithStatus, type StatusHarness } from "@/testutil";

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const renderService = async (): Promise<StatusHarness> =>
  await renderWithStatus(
    <>
      <Core.Service />
      <Modals.Stack />
    </>,
    { client: createTestClient(), status: CONNECTED },
  );

const disconnect = ({ setStatus }: StatusHarness): void =>
  act(() => setStatus({ ...connection.DEFAULT_STATUS, variant: "loading" }));

const connect = ({ setStatus }: StatusHarness): void => act(() => setStatus(CONNECTED));

/** Drops the connection for a moment, so the Console reads from the Core again. */
const reconnect = (harness: StatusHarness): void => {
  disconnect(harness);
  connect(harness);
};

const latest = (): Response => json({ version: "0.64.0" });

const click = async (name: string | RegExp): Promise<void> => {
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
  fireEvent.click(button);
};

const openQuestion = async (name: string) => {
  await click(name);
  return within(await screen.findByRole("dialog"));
};

const WAITING = createUpdate({ phase: "waiting", when_idle: true });

describe("Core.Service update", () => {
  beforeEach(() => vi.spyOn(console, "warn").mockImplementation(() => {}));
  afterEach(() => vi.restoreAllMocks());

  it("should say nothing about updates for the newest Core", async () => {
    const service = answerAsService();
    await renderService();
    expect(await screen.findByText("v0.63.0")).toBeTruthy();
    await waitFor(() => expect(service.latest).toHaveResolved());
    await act(async () => {});
    expect(screen.queryByText(/available$/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Update the Core" })).toBeNull();
  });

  it("should not check for a dev Core", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ version: "0.0.1" })),
      latest,
    });
    await renderService();
    expect(await screen.findByText("v0.0.1")).toBeTruthy();
    await act(async () => {});
    expect(service.latest).not.toHaveBeenCalled();
  });

  it("should install a newer version when nothing records", async () => {
    const service = answerAsService({ latest });
    await renderService();
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    const dialog = await openQuestion("Update the Core");
    expect(dialog.getByText("Update from v0.63.0 to v0.64.0?")).toBeTruthy();
    expect(dialog.getByText(/^An update now interrupts 2 recordings\./)).toBeTruthy();
    const items = dialog.getAllByRole("listitem").map((el) => el.textContent);
    expect(items[0]).toBe("Load cellsStays stopped");
    expect(items[1]).toMatch(/^Tank pressures/);
    expect(service.update).not.toHaveBeenCalled();
    fireEvent.click(
      dialog.getByRole("button", { name: /^Update when nothing records/ }),
    );
    await waitFor(() =>
      expect(service.update).toHaveBeenCalledExactlyOnceWith({
        version: "0.64.0",
        when_idle: true,
      }),
    );
  });

  it("should install a newer version now, and then read its first step", async () => {
    const service = answerAsService({ latest });
    service.update.mockImplementation(() => {
      service.retrieve.mockImplementation(() =>
        json(createInfo({ update: createUpdate() })),
      );
      return json({});
    });
    await renderService();
    const dialog = await openQuestion("Update the Core");
    fireEvent.click(dialog.getByRole("button", { name: "Update now" }));
    expect(await screen.findByText("Updating to v0.64.0")).toBeTruthy();
    expect(service.update).toHaveBeenCalledExactlyOnceWith({
      version: "0.64.0",
      when_idle: false,
    });
    expect(screen.getByText("Step 1 of 4: getting the new version")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Update the Core" })).toBeNull();
  });

  it("should offer only one time when nothing records", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ activities: [] })),
      latest,
    });
    await renderService();
    const dialog = await openQuestion("Update the Core");
    expect(dialog.queryByRole("list")).toBeNull();
    expect(dialog.queryByRole("button", { name: /nothing records/ })).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: /^Update now/ }));
    await waitFor(() =>
      expect(service.update).toHaveBeenCalledExactlyOnceWith({
        version: "0.64.0",
        when_idle: false,
      }),
    );
  });

  it("should not update the Core on Cancel", async () => {
    const service = answerAsService({ latest });
    await renderService();
    const dialog = await openQuestion("Update the Core");
    fireEvent.click(dialog.getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(service.update).not.toHaveBeenCalled();
  });

  it.each<[installation.UpdateBlock[], RegExp[]]>([
    [["setting_off"], [/turn on Allow updates from the Console\.$/]],
    [["not_encrypted"], [/Connect with TLS, or update in the Synnax Core tool/]],
    [
      ["setting_off", "not_encrypted"],
      [/^Updates from the Console are off\./, /is not encrypted\./],
    ],
  ])("should name each condition that is missing: %j", async (updateBlocks, texts) => {
    answerAsService({ retrieve: () => json(createInfo({ updateBlocks })), latest });
    await renderService();
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    for (const text of texts) expect(screen.getByText(text)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Update the Core" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Upgrade guide" })).toBeNull();
  });

  it("should lead to the upgrade guide on a system with no updates", async () => {
    const retrieve = (): Response => json(createInfo({ updateBlocks: ["no_service"] }));
    answerAsService({ retrieve, latest });
    await renderService();
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    expect(screen.getByText(/as a service on Windows or macOS/)).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Upgrade guide" }).getAttribute("href"),
    ).toBe("https://docs.synnaxlabs.com/reference/enterprise/upgrade");
  });

  it("should name the other ways when it cannot check, and check again", async () => {
    const service = answerAsService({
      latest: () => new Response("gone", { status: 503 }),
    });
    await renderService();
    expect(await screen.findByText("Can't check for a new version")).toBeTruthy();
    expect(screen.getByText(/select Update from a file\.$/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Upgrade guide" })).toBeNull();
    service.latest.mockImplementation(latest);
    await click("Check again");
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    expect(screen.queryByText("Can't check for a new version")).toBeNull();
  });

  it("should not name the tool on a system that has none", async () => {
    answerAsService({
      retrieve: () => json(createInfo({ updateBlocks: ["no_service"] })),
      latest: () => new Response("gone", { status: 503 }),
    });
    await renderService();
    expect(await screen.findByText("Can't check for a new version")).toBeTruthy();
    expect(screen.queryByText(/Synnax Core tool/)).toBeNull();
    expect(screen.getByRole("link", { name: "Upgrade guide" })).toBeTruthy();
  });

  it("should show what an update waits for, and install it now", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: WAITING })),
      latest,
    });
    const harness = await renderService();
    expect(
      await screen.findByText("v0.64.0 installs when nothing records"),
    ).toBeTruthy();
    expect(screen.getByText("Waits for Tank pressures and Load cells.")).toBeTruthy();
    expect(screen.queryByText("Version v0.64.0 available")).toBeNull();
    const dialog = await openQuestion("Update now");
    expect(dialog.queryByRole("button", { name: /nothing records/ })).toBeNull();
    // The Core stops before it answers.
    service.resumeUpdate.mockRejectedValue(new TypeError("Failed to fetch"));
    fireEvent.click(dialog.getByRole("button", { name: /^Update now/ }));
    await waitFor(() => expect(service.resumeUpdate).toHaveBeenCalledOnce());
    disconnect(harness);
    expect(await screen.findByText("Updating to v0.64.0")).toBeTruthy();
    expect(screen.getByText(/this page connects again by itself/)).toBeTruthy();
    expect(service.update).not.toHaveBeenCalled();
  });

  it("should go on when the Core stops during the request", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: WAITING })),
    });
    service.resumeUpdate.mockImplementation(() =>
      Response.json(
        { type: "freighter.interrupted", data: "server stopped during the request" },
        { status: 400 },
      ),
    );
    const harness = await renderService();
    const dialog = await openQuestion("Update now");
    fireEvent.click(dialog.getByRole("button", { name: /^Update now/ }));
    await waitFor(() => expect(service.resumeUpdate).toHaveBeenCalledOnce());
    disconnect(harness);
    expect(await screen.findByText("Updating to v0.64.0")).toBeTruthy();
  });

  it("should stay with the update that waits when the Core refuses", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: WAITING })),
    });
    service.resumeUpdate.mockImplementation(() =>
      Response.json({ type: "validation", data: "a hold is on" }, { status: 400 }),
    );
    const harness = await renderService();
    const dialog = await openQuestion("Update now");
    fireEvent.click(dialog.getByRole("button", { name: /^Update now/ }));
    await waitFor(() => expect(service.resumeUpdate).toHaveBeenCalledOnce());
    disconnect(harness);
    await act(async () => {});
    expect(screen.queryByText("Updating to v0.64.0")).toBeNull();
    expect(screen.getByText("v0.64.0 installs when nothing records")).toBeTruthy();
  });

  it("should cancel an update that waits", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: WAITING })),
      latest,
    });
    service.cancelUpdate.mockImplementation(() => {
      service.retrieve.mockImplementation(() => json(createInfo()));
      return json({});
    });
    await renderService();
    await click("Cancel");
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    expect(service.cancelUpdate).toHaveBeenCalledOnce();
  });

  it("should offer no change of an update that waits when it cannot", async () => {
    answerAsService({
      retrieve: () =>
        json(createInfo({ update: WAITING, updateBlocks: ["not_encrypted"] })),
    });
    await renderService();
    expect(
      await screen.findByText("v0.64.0 installs when nothing records"),
    ).toBeTruthy();
    expect(screen.getByText(/is not encrypted/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Update now" })).toBeNull();
  });

  it("should show the new version after the Core comes back", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: createUpdate() })),
      latest,
    });
    const harness = await renderService();
    expect(await screen.findByText("Updating to v0.64.0")).toBeTruthy();
    disconnect(harness);
    expect(screen.getByText("Updating to v0.64.0")).toBeTruthy();
    expect(screen.getByText(/this page connects again by itself/)).toBeTruthy();
    service.retrieve.mockImplementation(() =>
      json(createInfo({ version: "0.64.0", update: createUpdate({ step: "start" }) })),
    );
    connect(harness);
    expect(await screen.findByText("Step 4 of 4: updating the settings")).toBeTruthy();
    service.retrieve.mockImplementation(() => json(createInfo({ version: "0.64.0" })));
    reconnect(harness);
    expect(await screen.findByText("Updated to v0.64.0")).toBeTruthy();
    expect(screen.queryByText("Version v0.64.0 available")).toBeNull();
  });

  it("should say why the old version is back", async () => {
    const service = answerAsService({
      retrieve: () => json(createInfo({ update: createUpdate() })),
      latest,
    });
    const harness = await renderService();
    expect(await screen.findByText("Updating to v0.64.0")).toBeTruthy();
    service.retrieve.mockImplementation(() =>
      json(
        createInfo({
          update: createUpdate({
            phase: "failed",
            step: "restore",
            error: "update to Core 0.64.0 failed. Core 0.63.0 is back",
          }),
          undoneVersion: "0.64.0",
        }),
      ),
    );
    reconnect(harness);
    expect(await screen.findByText("Failed to update to v0.64.0")).toBeTruthy();
    expect(
      screen.getByText("Update to Core 0.64.0 failed. Core 0.63.0 is back."),
    ).toBeTruthy();
    // The Core refuses this version until a person allows it again.
    expect(await screen.findByText("Version v0.64.0 available")).toBeTruthy();
    expect(
      screen.getByText(/allow the version again in the Synnax Core tool/),
    ).toBeTruthy();
    expect(screen.queryByText("synnax update retry")).toBeNull();
    expect(screen.queryByRole("button", { name: "Update the Core" })).toBeNull();
  });

  it("should name the command that allows a version where the tool does not exist", async () => {
    answerAsService({
      retrieve: () =>
        json(createInfo({ undoneVersion: "0.64.0", updateBlocks: ["no_service"] })),
      latest,
    });
    await renderService();
    expect(await screen.findByText("synnax update retry")).toBeTruthy();
    expect(screen.queryByText(/Synnax Core tool/)).toBeNull();
  });

  it("should offer a version again that failed before it opened the data", async () => {
    const update = createUpdate({ phase: "failed", error: "the disk is full" });
    const service = answerAsService({
      retrieve: () => json(createInfo({ update })),
      latest,
    });
    await renderService();
    expect(await screen.findByText("Failed to update to v0.64.0")).toBeTruthy();
    expect(screen.getByText("The disk is full.")).toBeTruthy();
    const dialog = await openQuestion("Update the Core");
    fireEvent.click(dialog.getByRole("button", { name: "Update now" }));
    await waitFor(() => expect(service.update).toHaveBeenCalledOnce());
  });

  it("should offer a version that is newer than the one it went back from", async () => {
    answerAsService({
      retrieve: () => json(createInfo({ undoneVersion: "0.64.0" })),
      latest: () => json({ version: "0.64.1" }),
    });
    await renderService();
    expect(await screen.findByText("Version v0.64.1 available")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Update the Core" })).toBeTruthy();
    expect(screen.queryByText(/^The Core went back from this version/)).toBeNull();
  });

  it("should show an update that only downloads now and an undo by their names", async () => {
    const { retrieve } = answerAsService({
      retrieve: () => json(createInfo({ update: createUpdate({ when_idle: true }) })),
    });
    const harness = await renderService();
    expect(await screen.findByText("Getting v0.64.0")).toBeTruthy();
    retrieve.mockImplementation(() =>
      json(
        createInfo({
          update: createUpdate({ undo: true, to: "0.62.1", step: "install" }),
        }),
      ),
    );
    reconnect(harness);
    expect(await screen.findByText("Going back to v0.62.1")).toBeTruthy();
    expect(screen.getByText("Step 2 of 3: installing v0.62.1")).toBeTruthy();
  });
});
