// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { compare, search } from "@synnaxlabs/x";
import { act, renderHook, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";
import { renderCommands } from "@/app/command/testutil";
import { Command as PlatformCommand } from "@/platform/command";

describe("app/command/List", () => {
  it("should offer the Core commands and no Desktop commands", async () => {
    await renderCommands("lo");
    expect(await screen.findByText("Log out")).toBeTruthy();
    expect(screen.queryByText("Show logs")).toBeNull();
  });

  const sort = compare.by((c: PlatformCommand.Command) => c.commandName);

  // Searches every command, whatever the permissions and the open view show.
  const createSearch = (): ((term: string) => string[]) => {
    const { result } = renderHook(() =>
      List.useStaticData<string, PlatformCommand.Command>({
        data: Command.COMMANDS,
        sort,
        texts: PlatformCommand.searchTexts,
      }),
    );
    return (term) => {
      act(() => result.current.search(term));
      const { data, getItem } = result.current;
      return data.map((key) => getItem(key)?.commandName ?? key);
    };
  };

  it("should find each command first by its exact name", () => {
    const search = createSearch();
    const names = Command.COMMANDS.map(({ commandName }) => commandName);
    expect(names.map((name) => search(name)[0])).toEqual(names);
  });

  describe("aliases", () => {
    it("should find 'Change color theme' by toggle", () => {
      expect(createSearch()("toggle")).toContain("Change color theme");
    });

    it.each([
      ["dark mode", "Change color theme"],
      ["light mode", "Change color theme"],
      ["preferences", "Open settings"],
      ["hotkeys", "Edit keyboard shortcuts"],
      ["change keyboard shortcuts", "Edit keyboard shortcuts"],
      ["chart", "Create line plot"],
      ["graph", "Create line plot"],
      ["P&ID", "Create schematic"],
      ["fullscreen", "Toggle full screen"],
      ["maximize", "Toggle tab focus"],
      ["logout", "Log out"],
      ["exit", "Close dialog"],
      ["sequence", "Create Arc automation"],
      ["distribute", "Space evenly across"],
      ["deselect", "Clear explorer selection"],
      ["plc", "Connect Allen-Bradley controller"],
      ["manual", "Read documentation"],
      ["docs", "Read documentation"],
      ["opcua", "Connect OPC UA server"],
      ["national instruments", "Connect NI hardware"],
    ])("should find a command first by %s", (term, name) => {
      expect(createSearch()(term)[0]).toBe(name);
    });

    it("should put a name with a part of the term before another word", () => {
      expect(createSearch()("add channel")[0]).toBe("Create channel");
    });

    it.each(["new", "remove", "alarm", "sensor"])(
      "should find a command by %s",
      (term) => {
        expect(createSearch()(term)).not.toHaveLength(0);
      },
    );

    it("should give a command at most three, none of them in its name", () => {
      const wrong = Command.COMMANDS.filter(
        ({ commandName, aliases }) =>
          aliases.length > 3 ||
          new Set(aliases).size !== aliases.length ||
          aliases.some((alias) => search.matches(commandName, alias, { typos: false })),
      ).map(({ commandName }) => commandName);
      expect(wrong).toEqual([]);
    });
  });
});
