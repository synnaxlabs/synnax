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

const renderHandler = async (Cmd: Command.Command): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: null, bindings: BINDINGS });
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
    await renderCommand(Cmd);
    expect(screen.getByText("Hook Command")).toBeTruthy();
    expect(document.querySelector(".lyra-text--keyboard")).toBeNull();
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

    it("should draw a third-party logo in its brand color", async () => {
      expect(await renderIcon(<Icon.Logo.NI />)).toEqual("rgb(3, 181, 133)");
    });

    it("should draw a Synnax icon in the text color", async () => {
      expect(await renderIcon(<Icon.Device />)).toEqual("");
    });
  });
});
