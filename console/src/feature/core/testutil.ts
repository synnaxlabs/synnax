// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { fireEvent, getByLabelText } from "@testing-library/react";
import { onTestFinished, vi } from "vitest";

/** Hovers the connection half of the rendered Core.Badge to open its tooltip. */
export const hoverCoreBadge = (container: HTMLElement): void => {
  fireEvent.pointerOver(getByLabelText(container, "Core menu"), {
    pointerType: "mouse",
  });
};

/** Clicks the connection half of the rendered Core.Badge to open the Core menu. */
export const clickCoreBadge = (container: HTMLElement): void => {
  fireEvent.click(getByLabelText(container, "Core menu"));
};

/** Clicks the avatar of the rendered Core.Badge to open the account menu. */
export const clickAccountBadge = (container: HTMLElement): void => {
  fireEvent.click(getByLabelText(container, "Account menu"));
};

const STARTED = 1_790_014_509_000_000_000n;

/** Answers a request with a JSON body, as the Core does. */
export const json = (body: unknown): Response =>
  new Response(JSON.stringify(body), {
    headers: { "Content-Type": "application/json" },
  });

const ACTIVITIES = [
  { type: "task", name: "Tank pressures", started: String(STARTED), auto_start: true },
  { type: "task", name: "Load cells", started: String(STARTED), auto_start: false },
];

interface InfoOptions {
  activities?: object[];
  diskFull?: boolean;
  host?: string;
  backupVersion?: string;
}

/**
 * Creates the answer of a Core that runs as a service, as the Core sends it: with times
 * as strings.
 */
export const createInfo = ({
  activities = ACTIVITIES,
  diskFull = false,
  host = "test-cell-2",
  backupVersion = "0.62.1",
}: InfoOptions = {}): object => ({
  installation: {
    state: {
      version: "0.63.0",
      data: "/var/lib/synnax",
      phase: "running",
      step: "driver",
      process: 412,
      started: String(STARTED),
      updated: String(STARTED),
      addresses: [
        { host, port: 9090, secure: true, loopback: false, plain_loopback: false },
      ],
      activities,
      disk_full: diskFull,
    },
    last_backup: { time: String(STARTED), version: backupVersion },
    free_space: 120_500_000_000,
  },
});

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

type Answer = () => Response | Promise<Response>;

/**
 * Answers the requests for the service of the Core, because no test Core is one. Other
 * requests reach the test Core.
 * @param answers - The answers that differ from those of a Core that works.
 * @returns a spy for each endpoint.
 */
export const answerAsService = ({
  retrieve = () => json(createInfo()),
  retrieveLog = () => json({ entries: LOG }),
}: Partial<Record<"retrieve" | "retrieveLog", Answer>> = {}) => {
  const spies = {
    retrieve: vi.fn(retrieve),
    retrieveLog: vi.fn(retrieveLog),
    supportFile: vi.fn(() => new Response(new Uint8Array([80, 75]))),
    restart: vi.fn(() => json({})),
  };
  const endpoints: Record<string, Answer> = {
    retrieve: spies.retrieve,
    "log/retrieve": spies.retrieveLog,
    "support-file": spies.supportFile,
    restart: spies.restart,
  };
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const [, name] = url.split("?")[0].split("/api/v1/installation/");
    return await (name == null ? real(input, init) : endpoints[name]());
  });
  onTestFinished(() => spy.mockRestore());
  return spies;
};
