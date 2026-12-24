// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type installation, type Synnax as Client } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Core } from "@/feature/core";
import { Modals } from "@/platform/modals";
import { captureBrowserDownloads, createConsoleWrapper } from "@/testutil";

const STARTED = 1_790_014_509_000_000_000n;

type Answer = (body: unknown) => Response;

const json = (body: unknown): Response =>
  new Response(JSON.stringify(body), {
    headers: { "Content-Type": "application/json" },
  });

// As the Core sends them: with times as strings.
const createInfo = (activities: object[]): object => ({
  installation: {
    state: {
      version: "0.63.0",
      data: "/var/lib/synnax",
      phase: "running",
      step: "driver",
      process: 412,
      started: String(STARTED),
      updated: String(STARTED),
      addresses: [{ host: "test-cell-2", port: 9090, secure: true }],
      activities,
    },
    last_backup: { time: String(STARTED), version: "0.62.1" },
    free_space: 120_500_000_000,
  },
});

const ACTIVITIES = [
  { type: "task", name: "Tank pressures", started: String(STARTED), auto_start: true },
  { type: "task", name: "Load cells", started: String(STARTED), auto_start: false },
];

const LOG: object[] = [
  {
    time: String(STARTED),
    level: "info" satisfies installation.LogLevel,
    logger: "storage",
    message: "opened the store",
  },
  {
    time: String(STARTED),
    level: "error" satisfies installation.LogLevel,
    logger: "",
    message: "failed to write",
    error: "disk full",
    fields: "path=/data",
  },
];

/**
 * Answers the requests for the service of the Core, because no test Core is one. Other
 * requests reach the test Core.
 * @returns a spy for each endpoint.
 */
const answerAsService = (answers: Record<string, Answer> = {}) => {
  const endpoints = {
    retrieve: vi.fn<Answer>(() => json(createInfo(ACTIVITIES))),
    "log/retrieve": vi.fn<Answer>(() => json({ entries: LOG })),
    "support-file": vi.fn<Answer>(() => new Response(new Uint8Array([80, 75]))),
    restart: vi.fn<Answer>(() => json({})),
  };
  const all: Record<string, Answer> = { ...endpoints, ...answers };
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const [, name] = url.split("?")[0].split("/api/v1/installation/");
    return name == null ? await real(input, init) : all[name](init?.body);
  });
  onTestFinished(() => spy.mockRestore());
  return endpoints;
};

const renderService = async (client: Client = createTestClient()): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <>
      <Core.Service />
      <Modals.Stack />
    </>,
    { wrapper },
  );
};

const openRestart = async (): Promise<HTMLElement> => {
  const restart = await screen.findByRole("button", { name: "Restart" });
  await waitFor(() => expect(restart.getAttribute("aria-disabled")).toBeNull());
  fireEvent.click(restart);
  return await screen.findByRole("dialog");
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
    expect(screen.getByText("120.5 GB")).toBeTruthy();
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
      "log/retrieve": () => new Response("no file", { status: 500 }),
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
    retrieve.mockImplementation(() => json(createInfo([])));
    const dialog = within(await openRestart());
    expect(dialog.getByText("Restart the Core?")).toBeTruthy();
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

describe("Core.Service of a Core that is no service", () => {
  it.each<[string, (root: Client) => Promise<Client>]>([
    ["an administrator", async (root) => await Promise.resolve(root)],
    [
      "a user with no access",
      async (root) =>
        await createTestClientWithPolicy(root, {
          name: "test",
          objects: [{ type: "builtin", key: "license" }],
          actions: ["retrieve"],
        }),
    ],
  ])("should show nothing to %s", async (_, createClient) => {
    const client = await createClient(createTestClient());
    const spy = vi.spyOn(globalThis, "fetch");
    onTestFinished(() => spy.mockRestore());
    await renderService(client);
    const answered = (): boolean =>
      spy.mock.calls.some(([input]) =>
        String(input).endsWith("/installation/retrieve"),
      );
    await waitFor(() => expect(answered()).toBe(true));
    await Promise.all(spy.mock.results.map(async ({ value }) => await value));
    expect(screen.queryByText("Version")).toBeNull();
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });
});
