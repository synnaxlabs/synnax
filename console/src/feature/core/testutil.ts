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
  /** The free space of the disk, in bytes. */
  free?: number;
  activities?: object[];
  diskFull?: boolean;
  version?: string;
  update?: object;
  updateBlocks?: installation.UpdateBlock[];
  refusedVersion?: string;
  /** The hosts of the address, as the Core sends them. */
  hosts?: { host: string; network_host?: string };
  backupVersion?: string;
}

/** Creates an update from 0.63.0 to 0.64.0, as the Core sends it. */
export const createUpdate = (overrides: object = {}): object => ({
  from: "0.63.0",
  to: "0.64.0",
  phase: "running" satisfies installation.UpdatePhase,
  step: "download" satisfies installation.UpdateStep,
  when_idle: false,
  undo: false,
  refused: false,
  process: 511,
  started: String(STARTED),
  updated: String(STARTED),
  ...overrides,
});

/**
 * Creates the answer of a Core that runs as a service, as the Core sends it: with times
 * as strings.
 */
export const createInfo = ({
  activities = ACTIVITIES,
  diskFull = false,
  version = "0.63.0",
  update,
  updateBlocks = [],
  refusedVersion,
  hosts = { host: "localhost", network_host: "test-cell-2" },
  backupVersion = "0.62.1",
  free,
}: InfoOptions = {}): object => ({
  installation: {
    state: {
      version,
      data: "/var/lib/synnax",
      phase: "running",
      step: "serve",
      process: 412,
      started: String(STARTED),
      updated: String(STARTED),
      addresses: [
        { ...hosts, port: 9090, secure: true, loopback: false, plain_loopback: false },
      ],
      activities,
      disk_full: diskFull,
      disk:
        free == null
          ? undefined
          : { telemetry: "/var/lib/synnax", free, size: 500e9, reserve: 1e9 },
    },
    last_backup: { time: String(STARTED), version: backupVersion },
    update,
    update_blocks: updateBlocks,
    refused_version: refusedVersion,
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

const LATEST_PATH = "/releases/core/latest.json";

/**
 * Answers the requests for the service of the Core, because no test Core is one, and
 * for its newest release. Other requests reach the test Core.
 * @param answers - The answers that differ from those of a Core that works and has the
 * newest version.
 * @returns a spy for each endpoint.
 */
export const answerAsService = ({
  retrieve = () => json(createInfo()),
  retrieveLog = () => json({ entries: LOG }),
  latest = () => json({ version: "0.63.0" }),
}: Partial<Record<"retrieve" | "retrieveLog" | "latest", Answer>> = {}) => {
  const spies = {
    retrieve: vi.fn(retrieve),
    retrieveLog: vi.fn(retrieveLog),
    supportFile: vi.fn(() => new Response(new Uint8Array([80, 75]))),
    restart: vi.fn(() => json({})),
    update: vi.fn<(body: unknown) => Response | Promise<Response>>(() => json({})),
    resumeUpdate: vi.fn<Answer>(() => json({})),
    cancelUpdate: vi.fn<Answer>(() => json({})),
    latest: vi.fn(latest),
  };
  const endpoints: Record<string, Answer> = {
    retrieve: spies.retrieve,
    "log/retrieve": spies.retrieveLog,
    "support-file": spies.supportFile,
    restart: spies.restart,
    "update/resume": spies.resumeUpdate,
    "update/cancel": spies.cancelUpdate,
  };
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const [path] = url.split("?");
    if (path.endsWith(LATEST_PATH)) return await spies.latest();
    const [, name] = path.split("/api/v1/installation/");
    if (name == null) return await real(input, init);
    if (name === "update")
      return await spies.update(await new Request(input, init).json());
    return await endpoints[name]();
  });
  onTestFinished(() => spy.mockRestore());
  return spies;
};
