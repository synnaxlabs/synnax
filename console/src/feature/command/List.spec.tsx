// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Command } from "@/feature/command";
import { renderPalette } from "@/feature/command/testutil";

const command = (
  key: string,
  name: string,
  opts: Partial<Pick<Command.CreateParams, "useName" | "useVisible">> = {},
): Command.Command =>
  Command.create({
    key,
    name,
    icon: <Icon.Close />,
    useOnSelect: () => () => {},
    ...opts,
  });

describe("Command.List", () => {
  it("should hide commands whose useVisible returns false", async () => {
    const { openCommandPalette } = await renderPalette({
      commands: [
        command("a", "Alpha"),
        command("b", "Beta", { useVisible: () => false }),
      ],
    });
    await openCommandPalette();
    expect(await screen.findByText("Alpha")).toBeTruthy();
    await waitFor(() => expect(screen.queryByText("Beta")).toBeNull());
  });

  it("should show the empty state when no command matches the query", async () => {
    const { openCommandPalette } = await renderPalette({
      commands: [command("a", "Alpha")],
    });
    await openCommandPalette("no_such_command");
    await waitFor(() => expect(screen.getByText("No commands found")).toBeTruthy());
  });

  it("should order commands by name", async () => {
    const { openCommandPalette } = await renderPalette({
      commands: [command("z", "Zeta"), command("a", "Alpha")],
    });
    await openCommandPalette();
    const alpha = await screen.findByText("Alpha");
    const zeta = screen.getByText("Zeta");
    expect(
      alpha.compareDocumentPosition(zeta) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should order a command by the name that it shows now", async () => {
    const { openCommandPalette } = await renderPalette({
      commands: [
        command("a", "Alpha", { useName: () => "Zulu" }),
        command("m", "Mike"),
      ],
    });
    await openCommandPalette();
    const shown = await screen.findByText("Zulu");
    const other = screen.getByText("Mike");
    expect(screen.queryByText("Alpha")).toBeNull();
    expect(
      other.compareDocumentPosition(shown) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should put the exact name first when a longer name sorts before it", async () => {
    const { openCommandPalette } = await renderPalette({
      commands: [
        command("create_calculated", "Create calculated channel"),
        command("create", "Create channel"),
      ],
    });
    await openCommandPalette("Create channel");
    const exact = await screen.findByText("Create channel");
    const longer = screen.getByText("Create calculated channel");
    expect(
      exact.compareDocumentPosition(longer) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });
});
