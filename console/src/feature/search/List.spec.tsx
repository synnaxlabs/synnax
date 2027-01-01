// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType } from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  holdRequests,
} from "@synnaxlabs/client/testutil";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, type ReactNode, useState } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import { Panel } from "@/feature/panel";
import { Search } from "@/feature/search";
import { Command } from "@/platform/command";
import { Palette } from "@/platform/palette";
import { Search as PlatformSearch } from "@/platform/search";
import { Tree } from "@/platform/tree";
import { createConsoleWrapper, uniqueToken } from "@/testutil";

const client = createTestClient();

const PLACEHOLDER = <>Search</>;

// The keys of the rename commands, which share Mod+E, and of the result actions.
const BINDINGS = Command.createBindings([
  ...Panel.COMMANDS,
  ...Tree.COMMANDS,
  ...Search.COMMANDS,
]);

const NoPart = (): null => null;

// The pane of a channel draws a plot, which needs a browser.
const ITEMS: PlatformSearch.ListItems = {
  channel: PlatformSearch.createListItem({
    icon: <Icon.Channel />,
    useOnSelect: () => () => {},
    Pane: NoPart,
    ContextMenu: NoPart,
  }),
};

interface HarnessProps {
  items?: PlatformSearch.ListItems;
  /** What the workspace under the palette mounts. */
  children?: ReactNode;
}

const Harness = ({ items = ITEMS, children }: HarnessProps): ReactElement => {
  const [value, setValue] = useState("");
  // The select cursor listens only while its dialog is visible, as in the palette.
  return (
    <>
      {children}
      <Dialog.Frame visible>
        <Search.List
          items={items}
          value={value}
          inputPlaceholder={PLACEHOLDER}
          onChange={setValue}
        />
      </Dialog.Frame>
    </>
  );
};

const renderSearch = async (
  items?: PlatformSearch.ListItems,
  workspace?: ReactNode,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client, bindings: BINDINGS });
  render(<Harness items={items}>{workspace}</Harness>, { wrapper });
};

// The key a browser sends with each code the specs press.
const keyOf = (code: string): string => {
  if (code.startsWith("Key")) return code.slice(3).toLowerCase();
  return code.replace(/^(Control|Meta|Alt|Shift)(Left|Right)$/, "$1");
};

// Presses keys in the search field, which keeps the focus while the palette is open.
const press = (...codes: string[]): void => {
  const input = searchInput();
  const modifiers = {
    metaKey: codes.some((code) => code.startsWith("Meta")),
    ctrlKey: codes.some((code) => code.startsWith("Control")),
    altKey: codes.some((code) => code.startsWith("Alt")),
  };
  codes.forEach((code) =>
    fireEvent.keyDown(input, { key: keyOf(code), code, ...modifiers }),
  );
  codes
    .toReversed()
    .forEach((code) =>
      fireEvent.keyUp(input, { key: keyOf(code), code, ...modifiers }),
    );
};

const createChannels = async (count: number): Promise<channel.Channel[]> => {
  // One word: the Core matches each word of a term on its own.
  const token = uniqueName("ch").replace(/_/g, "");
  return await Promise.all(
    Array.from({ length: count }, (_, i) =>
      client.channels.create({
        name: `${token}${i}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      }),
    ),
  );
};

const searchInput = (): HTMLInputElement => {
  const input = document.querySelector<HTMLInputElement>(
    ".console-palette__input input",
  );
  if (input == null) throw new Error("search input not found");
  return input;
};

// The details pane also shows the name of the highlighted result, so a spec looks for a
// result's name only in the list.
const findListed = async (name: string): Promise<void> => {
  await waitFor(() => {
    const items = document.querySelectorAll(".console-palette__list .lyra-list__item");
    expect([...items].some((item) => item.textContent?.includes(name))).toBe(true);
  });
};

describe("Search.List", () => {
  it("shows the empty state once the search answers with nothing", async () => {
    await renderSearch({});
    // One word with no separators: the Core matches each word of a term on its own, by
    // prefix and edit distance, so a short word can hit another spec's fixture.
    fireEvent.change(searchInput(), {
      target: { value: uniqueName("nosuch").replace(/_/g, "") },
    });
    expect(screen.queryByText("No resources found")).toBeNull();
    await screen.findByText("No resources found");
  });

  it("lists the resources of its item types before the user types", async () => {
    await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const [first] = await client.resources.search({
      searchTerm: "",
      types: ["channel"],
      limit: 1,
    });
    await renderSearch();
    await findListed(first.name);
    expect(screen.queryByText("No resources found")).toBeNull();
  });

  it("finds a live resource by name and renders its search item", async () => {
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await renderSearch();
    fireEvent.change(searchInput(), { target: { value: ch.name } });
    await findListed(ch.name);
  });

  it("shows the new name of a result renamed while the palette is open", async () => {
    const token = uniqueName("plot").replace(/_/g, "");
    const proj = await client.projects.create({ name: uniqueName("proj") });
    const plot = await client.linePlots.create({ project: proj.key, name: token });
    await renderSearch(LinePlot.SEARCH_LIST_ITEMS);
    fireEvent.change(searchInput(), { target: { value: token } });
    await findListed(token);
    await client.linePlots.rename(plot.key, `${token} renamed`);
    await findListed(`${token} renamed`);
  });

  it("fires a search item's onSelect exactly once per mouse click", async () => {
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const onSelect = vi.fn();
    const TestItem = PlatformSearch.createListItem({
      icon: <Icon.Channel />,
      useOnSelect: () => onSelect,
      Pane: NoPart,
      ContextMenu: NoPart,
    });
    await renderSearch({ channel: TestItem });
    fireEvent.change(searchInput(), { target: { value: ch.name } });
    await waitFor(() => expect(screen.getByText(ch.name)).toBeTruthy());
    fireEvent.click(screen.getByText(ch.name));
    await waitFor(() => expect(onSelect).toHaveBeenCalledTimes(1));
    expect(onSelect.mock.calls[0][0].name).toEqual(ch.name);
  });

  describe("actions", () => {
    const onSelect = vi.fn();
    const beside = vi.fn();
    const plot = vi.fn();
    const rename = vi.fn();
    const renameTab = vi.fn();
    const save = vi.fn();
    const { Counted, counts, reset } = createRenderCounter();

    beforeEach(() => {
      vi.clearAllMocks();
      reset();
    });

    const Content = ({ item, ...rest }: PlatformSearch.ContentProps): ReactElement => (
      <Counted id={item.name}>
        <PlatformSearch.Row {...rest} name={item.name} icon={<Icon.Channel />} />
      </Counted>
    );

    const Pane = ({ item }: PlatformSearch.PartProps): ReactElement => (
      <>
        <span>{`pane ${item.name}`}</span>
        <Palette.ActionBar
          actions={[
            { slot: "enter", label: "Open", onClick: () => onSelect(item) },
            { slot: "beside", label: "Open beside", onClick: beside },
            { slot: "alt", label: "Plot", onClick: plot },
            { slot: "rename", label: "Rename", onClick: rename },
          ]}
        />
      </>
    );

    const ContextMenu = (): null => null;

    const TestItem = PlatformSearch.createListItem({
      useOnSelect: () => onSelect,
      Content,
      Pane,
      ContextMenu,
    });

    const RenameTab = (): null => {
      Shortcut.useCommand(Panel.RENAME_TAB_COMMAND, renameTab);
      return null;
    };

    // A focused tab that renames on Mod+E and saves on Cmd+Enter. Its area sits deeper
    // than the palette's, so only the focus lets the palette win.
    const Workspace = (): ReactElement => (
      <>
        <Shortcut.Area active>
          <Shortcut.Area active>
            <RenameTab />
          </Shortcut.Area>
        </Shortcut.Area>
        <Button.Button command={Shortcut.SUBMIT_COMMAND} onClick={save}>
          Save
        </Button.Button>
      </>
    );

    const renderActions = async (count: number): Promise<channel.Channel[]> => {
      const channels = await createChannels(count);
      await renderSearch({ channel: TestItem }, <Workspace />);
      fireEvent.change(searchInput(), {
        target: { value: channels[0].name.slice(0, -1) },
      });
      // A row marks the term in its name, so the name spans more than one element.
      await waitFor(() =>
        expect(
          document.querySelectorAll(".console-palette__list .lyra-list__item"),
        ).toHaveLength(count),
      );
      await screen.findByText("Open beside");
      return channels;
    };

    it("runs the click action of the highlighted result on Enter", async () => {
      const [ch] = await renderActions(1);
      press("Enter");
      expect(onSelect).toHaveBeenCalledTimes(1);
      expect(onSelect.mock.calls[0][0].name).toEqual(ch.name);
    });

    describe("Enter before the search answers", () => {
      const enterEarly = async (text: (first: string, second: string) => string) => {
        const [first, second] = await renderActions(2);
        press("ArrowDown");
        const held = holdRequests(client, "/resource/search");
        fireEvent.change(searchInput(), {
          target: { value: text(first.name, second.name) },
        });
        press("Enter");
        await waitFor(() => expect(held.sent()).toBeGreaterThan(0));
        await findListed(first.name);
        expect(onSelect).not.toHaveBeenCalled();
        return { held, second };
      };

      it("runs the first result of the text once it arrives", async () => {
        const { held, second } = await enterEarly((_, name) => name);
        held.release();
        await waitFor(() => expect(onSelect).toHaveBeenCalledOnce());
        expect(onSelect.mock.calls[0][0].name).toEqual(second.name);
      });

      it("runs nothing when the text changes after Enter", async () => {
        const { held, second } = await enterEarly((name) => name);
        fireEvent.change(searchInput(), { target: { value: second.name } });
        held.release();
        await screen.findByText(`pane ${second.name}`);
        expect(onSelect).not.toHaveBeenCalled();
      });

      it("runs nothing when nothing matches", async () => {
        const { held } = await enterEarly(() => uniqueToken());
        held.release();
        await screen.findByText("No resources found");
        expect(onSelect).not.toHaveBeenCalled();
      });

      it("runs nothing when the search fails", async () => {
        const [, second] = await renderActions(2);
        failRequests(client, "/resource/search", new Error("no answer"));
        fireEvent.change(searchInput(), { target: { value: second.name } });
        press("Enter");
        await waitFor(() => expect(screen.queryByText("Open beside")).toBeNull());
        expect(onSelect).not.toHaveBeenCalled();
      });

      it("runs the result of a text typed right after a failure", async () => {
        const [first, second] = await renderActions(2);
        let fails = true;
        failRequests(
          client,
          (target) => fails && target === "/resource/search",
          new Error("no answer"),
        );
        fireEvent.change(searchInput(), { target: { value: first.name } });
        await waitFor(() => expect(screen.queryByText("Open beside")).toBeNull());
        fails = false;
        fireEvent.change(searchInput(), { target: { value: second.name } });
        press("Enter");
        await waitFor(() => expect(onSelect).toHaveBeenCalledOnce());
        expect(onSelect.mock.calls[0][0].name).toEqual(second.name);
      });
    });

    it("runs no action on an older result until the search answers", async () => {
      const [first, second] = await renderActions(2);
      const openMenu = vi.fn((e: MouseEvent) => e.stopPropagation());
      document.addEventListener("contextmenu", openMenu, { capture: true });
      onTestFinished(() =>
        document.removeEventListener("contextmenu", openMenu, { capture: true }),
      );
      const pressAll = (): void => {
        press("ControlLeft", "Enter");
        press("AltLeft", "Enter");
        press("ControlLeft", "KeyE");
        press("ControlLeft", "KeyK");
      };
      const held = holdRequests(client, "/resource/search");
      const bar = document.querySelector(".console-palette__action-bar");
      const before = bar?.outerHTML;
      fireEvent.change(searchInput(), { target: { value: second.name } });
      pressAll();
      await waitFor(() => expect(held.sent()).toBeGreaterThan(0));
      await findListed(first.name);
      pressAll();
      [beside, plot, rename, openMenu, onSelect].forEach((action) =>
        expect(action).not.toHaveBeenCalled(),
      );
      // The keys do not fall through to the workspace, and the bar stays as it was.
      expect(renameTab).not.toHaveBeenCalled();
      expect(save).not.toHaveBeenCalled();
      expect(before).toBeDefined();
      expect(document.querySelector(".console-palette__action-bar")?.outerHTML).toBe(
        before,
      );
      held.release();
      await screen.findByText(`pane ${second.name}`);
      await waitFor(() => {
        press("ControlLeft", "KeyE");
        expect(rename).toHaveBeenCalled();
      });
    });

    it("renames the result and not the focused tab on Mod+E", async () => {
      await renderActions(1);
      press("ControlLeft", "KeyE");
      expect(rename).toHaveBeenCalledTimes(1);
      expect(renameTab).not.toHaveBeenCalled();
    });

    it("opens beside on Mod+Enter, and never runs Enter or a save", async () => {
      await renderActions(1);
      press("ControlLeft", "Enter");
      expect(beside).toHaveBeenCalledTimes(1);
      expect(onSelect).not.toHaveBeenCalled();
      expect(save).not.toHaveBeenCalled();
    });

    it("runs the type's own action on Alt+Enter, and never runs Enter", async () => {
      await renderActions(1);
      press("AltLeft", "Enter");
      expect(plot).toHaveBeenCalledTimes(1);
      expect(onSelect).not.toHaveBeenCalled();
    });

    it("opens the menu of the highlighted result on Mod+K", async () => {
      const [ch] = await renderActions(1);
      const opened: (string | null)[] = [];
      // jsdom has no top layer for the menu, so the spec stops the event first.
      const handleContextMenu = (e: MouseEvent): void => {
        e.stopPropagation();
        opened.push(e.target instanceof Element ? e.target.textContent : null);
      };
      document.addEventListener("contextmenu", handleContextMenu, { capture: true });
      press("ControlLeft", "KeyK");
      document.removeEventListener("contextmenu", handleContextMenu, { capture: true });
      expect(opened).toEqual([expect.stringContaining(ch.name)]);
      expect(onSelect).not.toHaveBeenCalled();
    });

    it("renders only the pane and the two rows a highlight move touches", async () => {
      await renderActions(3);
      const first = document.querySelector(".console-palette__pane span")?.textContent;
      reset();
      press("ArrowDown");
      await waitFor(() =>
        expect(
          document.querySelector(".console-palette__pane span")?.textContent,
        ).not.toEqual(first),
      );
      expect([...counts.values()]).toEqual([1, 1]);
    });
  });
});
