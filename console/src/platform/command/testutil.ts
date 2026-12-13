// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax as Client } from "@synnaxlabs/client";
import { Access } from "@synnaxlabs/pluto";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { expect } from "vitest";

import type { Command } from "@/platform/command";
import { renderHookWithConsole } from "@/testutil";

/**
 * Returns the command a domain offers under the name, so a spec can read its gate
 * without depending on the order of the domain's COMMANDS.
 * @throws {Error} if no command carries the name.
 */
export const findCommand = (
  commands: Command.Command[],
  name: string,
): Command.Command => {
  const command = commands.find(({ commandName }) => commandName === name);
  if (command == null) throw new Error(`no command named ${name}`);
  return command;
};

const findGate = (commands: Command.Command[], name: string): (() => boolean) => {
  const { useVisible } = findCommand(commands, name);
  assertDefined(useVisible);
  return useVisible;
};

/** Expects the command with the name to show to the client. */
export const expectOffered = async (
  commands: Command.Command[],
  name: string,
  client: Client,
): Promise<void> => {
  const { result } = await renderHookWithConsole(findGate(commands, name), { client });
  await waitFor(() => expect(result.current).toBe(true));
};

/**
 * Expects the command with the name to stay hidden from the client, once the grants of
 * the client to retrieve the resource load.
 */
export const expectWithheld = async (
  commands: Command.Command[],
  name: string,
  client: Client,
  resource: resource.ID,
): Promise<void> => {
  const useVisible = findGate(commands, name);
  const useGate = () => ({
    visible: useVisible(),
    loaded: Access.useRetrieveGranted(resource),
  });
  const { result } = await renderHookWithConsole(useGate, { client });
  await waitFor(() => expect(result.current.loaded).toBe(true));
  expect(result.current.visible).toBe(false);
};
