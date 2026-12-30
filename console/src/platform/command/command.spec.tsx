// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Command } from "@/platform/command";
import { Palette } from "@/platform/palette";
import { createConsoleWrapper } from "@/testutil";

const BINDINGS = { cc: ["Mod+O"] };

const renderCommand = async (
  Cmd: Command.Command,
  extra?: ReactElement,
  bindings: Record<string, string[]> = BINDINGS,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: null, bindings });
  // The palette opens after the areas mount, so it reads the handlers they provide.
  const { rerender } = render(<>{extra}</>, { wrapper });
  rerender(
    <>
      {extra}
      <Select.Frame<string, undefined> data={[Cmd.key]} onChange={vi.fn()}>
        <List.Scroll>
          <List.Items<string>>{Component.renderProp(Cmd)}</List.Items>
        </List.Scroll>
      </Select.Frame>
    </>,
  );
};

const renderHandler = async (
  Cmd: Command.Command,
  bindings: Record<string, string[]> = BINDINGS,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: null, bindings });
  const { Handler } = Cmd;
  if (Handler == null) throw new Error("the command has no handler");
  render(<Handler />, { wrapper });
};

// The wrapper names Linux as the OS, so Mod is Ctrl.
const pressModO = (): void => {
  fireEvent.keyDown(document.body, { key: "o", code: "KeyO", ctrlKey: true });
};

interface ProvidesProps {
  handler: () => void;
}

const Provides = ({ handler }: ProvidesProps): null => {
  Shortcut.useCommand("cc", handler);
  return null;
};

// Runs a command the way the menu bar does.
const RunsFromMenu = ({ command }: { command: string }): ReactElement => {
  const { run } = Shortcut.useContext();
  return <button onClick={() => run(command)}>Menu item</button>;
};

const ProvidesOther = (): null => {
  Shortcut.useCommand("other", vi.fn());
  return null;
};

describe("Command.create", () => {
  it("should invoke the hook-produced callback when the command is selected", async () => {
    const onSelect = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
    });
    await renderCommand(Cmd);
    await act(async () => {
      fireEvent.click(screen.getByText("Hook Command"));
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("should show the keys that the window binds to the command", async () => {
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => vi.fn(),
      keys: ["Mod+O"],
    });
    await renderCommand(Cmd);
    expect(screen.getByText("Ctrl")).toBeTruthy();
    expect(screen.getByText("O")).toBeTruthy();
  });

  it("should hide a key that a deeper area runs another command with", async () => {
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => vi.fn(),
      keys: ["Mod+O"],
    });
    const { Handler } = Cmd;
    if (Handler == null) throw new Error("the command has no handler");
    await renderCommand(
      Cmd,
      <>
        <Handler />
        <Shortcut.Area active>
          <ProvidesOther />
        </Shortcut.Area>
      </>,
      { cc: ["Mod+O"], other: ["Mod+O"] },
    );
    expect(screen.getByText("Hook Command")).toBeTruthy();
    expect(document.querySelector(".lyra-text--keyboard")).toBeNull();
  });

  it("should run the action when the command's keys are pressed", async () => {
    const onSelect = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
      keys: ["Mod+O"],
    });
    await renderHandler(Cmd);
    pressModO();
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("should run the key action on a key press, and the action from the palette", async () => {
    const onSelect = vi.fn();
    const onKey = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
      useOnKey: () => onKey,
      keys: ["Mod+O"],
    });
    await renderCommand(Cmd, Cmd.Handler != null ? <Cmd.Handler /> : undefined);
    pressModO();
    expect(onKey).toHaveBeenCalledTimes(1);
    expect(onSelect).not.toHaveBeenCalled();
    await act(async () => {
      fireEvent.click(screen.getByText("Hook Command"));
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onKey).toHaveBeenCalledTimes(1);
  });

  it("should run the palette's action when a menu runs the command", async () => {
    const onSelect = vi.fn();
    const onKey = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
      useOnKey: () => onKey,
    });
    const { wrapper } = await createConsoleWrapper({ client: null, bindings: {} });
    const { Handler } = Cmd;
    if (Handler == null) throw new Error("the command has no handler");
    render(
      <>
        <Handler inMenu />
        <RunsFromMenu command="cc" />
      </>,
      { wrapper },
    );
    fireEvent.click(screen.getByText("Menu item"));
    expect(onSelect).toHaveBeenCalledOnce();
    expect(onKey).not.toHaveBeenCalled();
  });

  it("should not run the action while the command is not visible", async () => {
    const onSelect = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
      useVisible: () => false,
      keys: ["Mod+O"],
    });
    await renderHandler(Cmd);
    pressModO();
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("should give no handler to a command that an area provides", () => {
    const Cmd = Command.create({
      key: "cc",
      name: "Area Command",
      icon: <Icon.Close />,
      keys: ["Mod+O"],
    });
    expect(Cmd.Handler).toBeUndefined();
  });

  it("should run the area's action when the command is selected", async () => {
    const handler = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Area Command",
      icon: <Icon.Close />,
      keys: ["Mod+O"],
    });
    await renderCommand(Cmd, <Provides handler={handler} />);
    await act(async () => {
      fireEvent.click(screen.getByText("Area Command"));
    });
    expect(handler).toHaveBeenCalledTimes(1);
  });

  it("should leave a command with no shortcut unadorned", async () => {
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => vi.fn(),
    });
    await renderCommand(Cmd, undefined, {});
    expect(screen.getByText("Hook Command")).toBeTruthy();
    expect(document.querySelector(".lyra-text--keyboard")).toBeNull();
  });

  it("should show the keys a person gave a command with none by default", async () => {
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => vi.fn(),
    });
    await renderCommand(Cmd);
    expect(screen.getByText("Ctrl")).toBeTruthy();
    expect(screen.getByText("O")).toBeTruthy();
  });

  it("should run a command with no default keys once a person gives it keys", async () => {
    const onSelect = vi.fn();
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect: () => onSelect,
    });
    await renderHandler(Cmd);
    pressModO();
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("should not call the command's hooks while no key runs it", async () => {
    const useOnSelect = vi.fn(() => vi.fn());
    const useVisible = vi.fn(() => true);
    const Cmd = Command.create({
      key: "cc",
      name: "Hook Command",
      icon: <Icon.Close />,
      useOnSelect,
      useVisible,
    });
    await renderHandler(Cmd, {});
    expect(useOnSelect).not.toHaveBeenCalled();
    expect(useVisible).not.toHaveBeenCalled();
  });

  describe("aliases", () => {
    const Theme = Command.create({
      key: "theme",
      name: "Change color theme",
      icon: <Icon.DarkMode />,
      aliases: ["toggle", "dark mode", "light mode"],
      useOnSelect: () => () => {},
    });

    const Logout = Command.create({
      key: "log_out",
      name: "Log out",
      icon: <Icon.Logout />,
      aliases: ["logout", "disconnect"],
      useOnSelect: () => () => {},
    });

    const renderSearch = async (
      term: string,
      Cmd: Command.Command = Theme,
    ): Promise<string | null> => {
      const { wrapper } = await createConsoleWrapper({ client: null });
      render(
        <Palette.BaseList<Command.Command>
          data={[Cmd.key]}
          getItem={
            ((key: string | string[]) =>
              Array.isArray(key) ? [Cmd] : Cmd) as List.GetItem<string, Command.Command>
          }
          search={() => {}}
          value={`>${term}`}
          onChange={() => {}}
          prefix=">"
          inputPlaceholder={<>Search</>}
          listItem={Component.renderProp(Cmd)}
        />,
        { wrapper },
      );
      return (await screen.findByRole("option")).textContent;
    };

    it.each([
      { term: "toggle", shown: "toggle" },
      { term: "togg", shown: "toggle" },
      { term: "toggle theme", shown: "toggle" },
      { term: "toggle-theme", shown: "toggle" },
      { term: "dark", shown: "dark mode" },
      { term: "light mode", shown: "light mode" },
    ])("should show $shown after the name for $term", async ({ term, shown }) => {
      expect(await renderSearch(term)).toBe(`Change color theme${shown}`);
    });

    it.each([
      { term: "log file", shown: "" },
      { term: "log disconnect", shown: "disconnect" },
    ])("should explain only the words that the name lacks for $term", async (c) => {
      expect(await renderSearch(c.term, Logout)).toBe(`Log out${c.shown}`);
    });

    it.each(["", "theme", "change color", "colour"])(
      "should show only the name for '%s'",
      async (term) => {
        expect(await renderSearch(term)).toBe("Change color theme");
      },
    );
  });

  describe("icon", () => {
    const renderIcon = async (icon: Icon.ReactElement): Promise<string | undefined> => {
      await renderCommand(
        Command.create({
          key: "cc",
          name: "Connect",
          icon,
          useOnSelect: () => vi.fn(),
        }),
      );
      return screen.getByText("Connect").querySelector("svg")?.style.color;
    };

    it("should draw a third-party logo in the text color", async () => {
      expect(await renderIcon(<Icon.Logo.NI />)).toEqual("");
    });
  });
});

describe("Command.createBindings", () => {
  const create = (key: string, keys?: string[]): Command.Command =>
    Command.create({ key, name: key, icon: <Icon.Close />, keys });

  it("should give each command its default keys", () => {
    expect(Command.createBindings([create("a", ["Mod+O"]), create("b")])).toEqual({
      a: ["Mod+O"],
    });
  });

  it("should drop the keys the runtime keeps for itself", () => {
    const bindings = Command.createBindings([create("a", ["Mod+Shift+W", "Mod+O"])], {
      reserved: ["Shift+Mod+W"],
    });
    expect(bindings).toEqual({ a: ["Mod+O"] });
  });

  it("should replace the default keys with the keys a person set", () => {
    const bindings = Command.createBindings([create("a", ["Mod+O"])], {
      keys: { a: ["Alt+O"] },
    });
    expect(bindings).toEqual({ a: ["Alt+O"] });
  });

  it("should keep an empty entry for a command whose keys a person removed", () => {
    const bindings = Command.createBindings([create("a", ["Mod+O"])], {
      keys: { a: [] },
    });
    expect(bindings).toEqual({ a: [] });
  });

  it("should give keys to a command with none by default", () => {
    const bindings = Command.createBindings([create("a")], { keys: { a: ["Mod+O"] } });
    expect(bindings).toEqual({ a: ["Mod+O"] });
  });

  it("should ignore the keys a person set for a command that does not exist", () => {
    const bindings = Command.createBindings([create("a")], { keys: { b: ["Mod+O"] } });
    expect(bindings).toEqual({});
  });

  it("should drop the keys that type a character while single keys are off", () => {
    const keys = ["R", "Shift+R", "Shift+/", "Space", "Mod+R", "Alt+H", "F2", "Escape"];
    const bindings = Command.createBindings([create("a", keys)], {
      singleKeysDisabled: true,
    });
    expect(bindings).toEqual({ a: ["Mod+R", "Alt+H", "F2", "Escape"] });
  });

  it("should drop the + key while single keys are off, since it types a character", () => {
    const keys = ["Plus", "Shift+Plus", "Mod+Plus"];
    const bindings = Command.createBindings([create("a", keys)], {
      singleKeysDisabled: true,
    });
    expect(bindings).toEqual({ a: ["Mod+Plus"] });
  });
});
