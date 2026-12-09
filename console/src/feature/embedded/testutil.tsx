// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Synnax as Client } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  TEST_USER_PASSWORD,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { scheduler } from "@synnaxlabs/x";
import { emit } from "@tauri-apps/api/event";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { act, cleanup, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { expect, type Mock, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { Embedded } from "@/feature/embedded";
import { Modals } from "@/platform/modals";
import type { Portal } from "@/platform/portal";
import { Session } from "@/session";
import {
  createConsoleWrapper,
  disableActEnvironment,
  type TestStore,
} from "@/testutil";

/** The state of the embedded Core that the Desktop shell reports. */
export type Status = Parameters<Parameters<typeof Embedded.onStatusChange>[0]>[0];

/** The run history of the embedded Core that the Desktop shell keeps. */
export type History = Awaited<ReturnType<typeof Embedded.retrieveHistory>>;

export const RUNNING: Status = {
  state: "running",
  connection: {
    host: "127.0.0.1",
    port: 49152,
    username: "synnax",
    password: "launch-secret",
  },
};

export interface DesktopUser {
  /** Logs in as the user. */
  client: Client;
  /** A running Core at the address of the test Core, with the user's credentials. */
  live: Status;
}

/**
 * Creates a user for one spec file. API keys belong to their user, so specs on one Core
 * cannot see or delete each other's keys.
 */
export const createDesktopUser = async (): Promise<DesktopUser> => {
  const client = await createTestClientWithRole(createTestClient(), "Owner");
  const { username = "" } = client.params;
  const { host, port } = testClientParams();
  return {
    client,
    live: {
      state: "running",
      connection: { host, port: Number(port), username, password: TEST_USER_PASSWORD },
    },
  };
};

/** Deletes the API keys of the client's user that the test creates, once it ends. */
export const deleteKeysCreatedByTest = async (client: Client): Promise<void> => {
  const before = new Set((await client.auth.apiKeys.retrieve()).map((k) => k.key));
  onTestFinished(async () => {
    const created = (await client.auth.apiKeys.retrieve()).filter(
      (k) => !before.has(k.key),
    );
    await client.auth.apiKeys.delete(...created.map((k) => k.key));
  });
};

/** @returns The keys of the API keys of the client's user, sorted. */
export const retrieveKeyIDs = async (client: Client): Promise<string[]> =>
  (await client.auth.apiKeys.retrieve()).map((k) => k.key).sort();

/** Creates a client of the test Core that logs in with an API key, as a script does. */
export const createScriptClient = (apiKey: string): Client => {
  const { host, port } = testClientParams();
  const script = new Client({ host, port: Number(port), apiKey, insecure: true });
  onTestFinished(() => script.close());
  return script;
};

export interface MockedSupervisor {
  /** Receives the name of every supervisor command the app invokes. */
  commands: Mock<(cmd: string) => void>;
  /**
   * Delivers a status change as the Desktop shell does, once the app listens for it.
   */
  emitStatus: (status: Status) => Promise<void>;
}

/** Answers one supervisor command from the arguments the app sent with it. */
export type CommandHandler = (args: unknown) => unknown;

/**
 * Stands in for the Desktop shell. Undo it with {@link clearSupervisor}.
 * @param retrieveStatus - Answers the status command.
 * @param handlers - Answer other commands, keyed by command name. A command without a
 * handler resolves with nothing.
 */
export const mockSupervisor = (
  retrieveStatus: () => Status | Promise<Status>,
  handlers: Record<string, CommandHandler> = {},
): MockedSupervisor => {
  const commands = vi.fn<(cmd: string) => void>();
  mockIPC(
    (cmd, args) => {
      if (!cmd.startsWith("supervisor_")) return undefined;
      commands(cmd);
      if (cmd === "supervisor_status") return retrieveStatus();
      return handlers[cmd]?.(args);
    },
    { shouldMockEvents: true },
  );
  return {
    commands,
    emitStatus: async (status) => {
      // The app asks for the status only after its listener is in place.
      await waitFor(() => expect(commands).toHaveBeenCalledWith("supervisor_status"));
      await act(async () => await emit("supervisor://status", status));
    },
  };
};

/** Stands in for the discovery file that the Desktop shell writes for scripts. */
export interface DiscoveryFile {
  /** The API key the app saved last, or null before the first save. */
  apiKey: string | null;
  /** A key that Synnax Desktop 1.1 saved in plaintext, until the app forgets it. */
  legacy: string | null;
}

const saveArgsZ = z.object({ apiKey: z.string(), replaces: z.string().nullable() });
const forgetArgsZ = z.object({ apiKey: z.string() });

/**
 * Creates a discovery file and the supervisor command handlers that read and write it,
 * with the compare-and-swap of the shell. Pass the handlers to {@link mockSupervisor}.
 * @param beforeSave - Runs before each save compares, as another window that saves
 * first.
 */
export const createDiscoveryFile = (
  apiKey: string | null = null,
  beforeSave?: (file: DiscoveryFile, apiKey: string) => void | Promise<void>,
): { file: DiscoveryFile; handlers: Record<string, CommandHandler> } => {
  const file: DiscoveryFile = { apiKey, legacy: null };
  return {
    file,
    handlers: {
      supervisor_api_key: () => file.apiKey,
      supervisor_legacy_api_key: () => file.legacy,
      supervisor_forget_legacy_api_key: (args) => {
        if (forgetArgsZ.parse(args).apiKey === file.legacy) file.legacy = null;
      },
      supervisor_save_api_key: async (args) => {
        const { apiKey, replaces } = saveArgsZ.parse(args);
        await beforeSave?.(file, apiKey);
        if (file.apiKey !== replaces) return false;
        file.apiKey = apiKey;
        return true;
      },
    },
  };
};

/**
 * Unmounts the tree, then removes the mocked shell once its async cleanups unlisten.
 */
export const clearSupervisor = async (): Promise<void> => {
  cleanup();
  await scheduler.nextTask();
  clearMocks();
};

const SynnaxProvider = ({ children }: PropsWithChildren): ReactElement => (
  <Synnax.Provider connParams={Embedded.useConnParams()}>{children}</Synnax.Provider>
);

/**
 * Creates the provider stack of a Desktop window: the client follows the embedded Core,
 * exactly as the production Pluto context does, and a modal stack is mounted. The
 * portal defaults to one that cannot be reached.
 */
export const createDesktopWrapper = async (
  portal?: Portal.Client,
): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  disableActEnvironment();
  const { wrapper: Console, store } = await createConsoleWrapper({
    client: null,
    portal,
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Embedded.Provider>
      <Console>
        <SynnaxProvider>
          <Session.SettledProvider>{children}</Session.SettledProvider>
          <Modals.Stack />
        </SynnaxProvider>
      </Console>
    </Embedded.Provider>
  );
  Wrapper.displayName = "DesktopWrapper";
  return { wrapper: Wrapper, store };
};
