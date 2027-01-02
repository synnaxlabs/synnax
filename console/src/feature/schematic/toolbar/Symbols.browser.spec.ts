// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  group,
  label,
  NotFoundError,
  panel,
  project,
  ranger,
  type schematic,
  schematic as schematicClient,
  type Synnax,
} from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Schematic } from "@synnaxlabs/pluto";
import { theming } from "@synnaxlabs/pluto/ether";
import { color } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import {
  client,
  createLegacySymbolFile,
  createSymbolPayload,
  createValveNode,
  findToolbarTab,
  getPane,
  preloadTab,
  renderSchematic,
  STUB_REGISTRY,
  SYMBOL_FILE_DROP_PROMPT,
  TabContent,
  TabToolbar,
} from "@/feature/schematic/testutil";
import { findButton } from "@/platform/modals/testutil";
import { createInEachScope } from "@/platform/project/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  captureBrowserDownloads,
  countEditableText,
  createTestClientWithGrants,
  fakePickedFile,
  getBySelector,
  type Grants,
  HaulProvider,
  interceptFilePicker,
  removeSaveFilePicker,
} from "@/testutil";

afterEach(() => {
  vi.restoreAllMocks();
  removeSaveFilePicker();
});

const SEARCH = "Search symbols";
const GROUP_IMPORT_PROMPT = "Drop a .zip or folder here";

const renderSymbolsToolbar = async (as?: Synnax) =>
  await renderSchematic(TabToolbar, {
    sessionState: { editable: true },
    additionalRegistry: theming.REGISTRY,
    as,
  });

type Store = Awaited<ReturnType<typeof renderSymbolsToolbar>>["store"];

// The keys of the built-in items of the tab, which Recent can list.
const STATIC_KEYS = [...new Set(Schematic.Node.GROUPS.flatMap((g) => g.symbols))];

// The names of the symbols that the tab shows, in order.
const shownSymbols = (): (string | null)[] =>
  Array.from(
    document.querySelectorAll(".console-schematic-symbols__button > small"),
    (el) => el.textContent,
  );

// The count that the Recent item of the group list shows.
const recentCount = async (): Promise<string | null | undefined> =>
  (await screen.findByText("Recent"))
    .closest(".console-schematic__symbols-groups-item")
    ?.querySelector(".console-schematic__symbols-count")?.textContent;

// The symbols that the session saves for Recent, newest first.
const savedRecent = (store: Store): string[] =>
  store.getState()[Session.Schematic.SLICE_NAME].recentSymbols;

const createRemoteSymbolGroup = async (
  symbolNames: string[],
): Promise<{ grp: group.Group; symbols: schematic.symbol.Symbol[] }> => {
  const grp = await client.groups.create({
    scope: "schematic_symbol",
    name: uniqueName("remote_grp"),
  });
  const symbols: schematic.symbol.Symbol[] = [];
  for (const name of symbolNames)
    symbols.push(
      await client.schematics.symbols.create({
        ...createSymbolPayload(name),
        group: grp.key,
      }),
    );
  return { grp, symbols };
};

await preloadTab();

describe("Schematic toolbar Symbols", () => {
  it("adds a symbol with no built-in spec as its own variant node", async () => {
    const { key } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Gauge"));
    await waitFor(async () => {
      const retrieved = await client.schematics.retrieve(key);
      expect(retrieved.nodes).toHaveLength(1);
      expect(retrieved.nodes[0].config).toMatchObject({ variant: "gauge" });
    });
  });

  // These previews hold a real control, which would take the press from their cell.
  it.each(["button", "input", "setpoint", "select"])(
    "adds a symbol from a press on the %s preview",
    async (variant) => {
      const { key } = await renderSymbolsToolbar();
      await screen.findByText("Gauge");
      const cell = getBySelector(document, `#${variant}`);
      const preview = getBySelector(cell, "button, input, .lyra-btn");
      await waitFor(() =>
        expect(preview.getBoundingClientRect().height).toBeGreaterThan(0),
      );
      const at = preview.getBoundingClientRect();
      const origin = cell.getBoundingClientRect();
      await userEvent.click(cell, {
        position: {
          x: at.x + at.width / 2 - origin.x,
          y: at.y + at.height / 2 - origin.y,
        },
      });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.map(({ config }) => config.variant)).toEqual([variant]);
      });
    },
  );

  it("switches symbol groups and persists the selection", async () => {
    const { key, store } = await renderSymbolsToolbar();
    await screen.findByText("Gauge");
    fireEvent.click(screen.getByText("Valves"));
    await waitFor(() =>
      expect(
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
          .selectedSymbolGroup,
      ).toBe("valves"),
    );
    expect(await screen.findByText("Ball")).toBeDefined();
  });

  it("should show the first group when the saved group is no longer listed", async () => {
    // v0.62 saved "process", a group that the built-in groups no longer hold.
    await renderSchematic(TabToolbar, {
      sessionState: {
        editable: true,
        toolbar: {
          selectedTab: "symbols",
          selectedSymbolGroup: "process",
          symbolSet: "full",
          changing: false,
        },
      },
      additionalRegistry: theming.REGISTRY,
    });
    expect(await screen.findByText("Gauge")).toBeDefined();
  });

  it("should list the symbols placed last under Recent, newest first", async () => {
    const { store } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Gauge"));
    fireEvent.click(screen.getByText("Valves"));
    fireEvent.click(await screen.findByText("Ball"));
    fireEvent.click(screen.getByText("Recent"));
    await waitFor(() => expect(shownSymbols()).toEqual(["Ball", "Gauge"]));
    expect(savedRecent(store)).toEqual(["ball_valve", "gauge"]);
  });

  it("should list the symbols on the schematic under Recent, last placed first", async () => {
    // A valve node stores the old name valve, which the Gate item stands for.
    await renderSchematic(TabToolbar, {
      schematic: {
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: createValveNode() },
          {
            key: "n2",
            position: { x: 0, y: 0 },
            config: Schematic.Node.createConfig({ variant: "gauge" }),
          },
        ],
      },
      sessionState: { editable: true },
      additionalRegistry: theming.REGISTRY,
    });
    fireEvent.click(await screen.findByText("Recent"));
    await waitFor(() => expect(shownSymbols()).toEqual(["Gauge", "Gate"]));
  });

  it("should fill Recent past a saved symbol that was deleted", async () => {
    const {
      symbols: [symbol],
    } = await createRemoteSymbolGroup([uniqueName("deleted_recent_sym")]);
    await client.schematics.symbols.delete([symbol.key]);
    const saved = STATIC_KEYS.filter((key) => key !== "gauge").slice(0, 19);
    const { store } = await renderSchematic(TabToolbar, {
      schematic: {
        nodes: [
          {
            key: "n1",
            position: { x: 0, y: 0 },
            config: Schematic.Node.createConfig({ variant: "gauge" }),
          },
        ],
      },
      sessionState: { editable: true },
      additionalRegistry: theming.REGISTRY,
    });
    act(() => {
      for (const key of [symbol.key, ...saved])
        store.dispatch(Session.Schematic.recordSymbolUse({ symbol: key }));
    });
    // The deleted symbol holds one of the 20 saved places, so the schematic's gauge
    // takes the last place in the list.
    await waitFor(async () => expect(await recentCount()).toBe("20"));
  });

  it("should list a recent custom symbol that sorts past the first page", async () => {
    const name = uniqueName("zz_recent_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    // The symbols list by name, so these fill the first page ahead of the recent one.
    const fillers = await client.schematics.symbols.create({
      symbols: Array.from({ length: 60 }, () => createSymbolPayload(uniqueName("aa"))),
    });
    onTestFinished(
      async () => await client.schematics.symbols.delete(fillers.map((s) => s.key)),
    );
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText(name));
    fireEvent.click(screen.getByText("Recent"));
    expect(await screen.findByText(name)).toBeDefined();
  });

  it("should drop a deleted custom symbol from the Recent count", async () => {
    const {
      symbols: [symbol],
    } = await createRemoteSymbolGroup([uniqueName("deleted_recent_sym")]);
    const { store } = await renderSymbolsToolbar();
    act(() => {
      store.dispatch(Session.Schematic.recordSymbolUse({ symbol: symbol.key }));
    });
    await waitFor(async () => expect(await recentCount()).toBe("1"));
    await client.schematics.symbols.delete([symbol.key]);
    await waitFor(async () => expect(await recentCount()).toBe("0"));
  });

  it("should fade a cut group name with no ellipsis", async () => {
    const name = uniqueName("a_group_name_far_wider_than_the_list_of_groups");
    await client.groups.create({ scope: "schematic_symbol", name });
    await renderSymbolsToolbar();
    const custom = await screen.findByText(name);
    expect(custom.scrollWidth).toBeGreaterThan(custom.clientWidth);
    for (const el of [screen.getByText("Pumps and compressors"), custom]) {
      expect(el.className).toContain("lyra-text--overflow-fade");
      expect(getComputedStyle(el).textOverflow).not.toBe("ellipsis");
    }
  });

  it("lists a symbol group past the first page of groups", async () => {
    const keys: group.Key[] = [];
    onTestFinished(async () => await client.groups.delete(keys));
    await Promise.all(
      Array.from({ length: 1000 }, async () => {
        const { key } = await client.groups.create({
          scope: "schematic_symbol",
          name: uniqueName("filler_grp"),
        });
        keys.push(key);
      }),
    );
    // The Core lists groups by key, so this key puts the group after every filler.
    const last = await client.groups.create({
      key: `ffffffff-ffff-4fff-bfff-${crypto.randomUUID().slice(-12)}`,
      scope: "schematic_symbol",
      name: uniqueName("last_grp"),
    });
    keys.push(last.key);
    await renderSymbolsToolbar();
    expect(await screen.findByText(last.name)).toBeTruthy();
  });

  it("searches static symbols across groups", async () => {
    await renderSymbolsToolbar();
    await screen.findByText("Gauge");
    const search = screen.getByPlaceholderText(SEARCH);
    fireEvent.change(search, { target: { value: "tank" } });
    expect(await screen.findByText("Tank")).toBeDefined();
  });

  it.each(["Value", "Text display", "State indicator"])(
    "should find the readout by its old name, %s",
    async (term) => {
      await renderSymbolsToolbar();
      await screen.findByText("Gauge");
      fireEvent.change(screen.getByPlaceholderText(SEARCH), {
        target: { value: term },
      });
      await waitFor(() => expect(shownSymbols()[0]).toBe("Readout"));
    },
  );

  it("should search every symbol while one of the user's groups is selected", async () => {
    const name = uniqueName("other_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    await screen.findByText(name);
    fireEvent.change(screen.getByPlaceholderText(SEARCH), {
      target: { value: "tank" },
    });
    expect(await screen.findByText("Tank")).toBeDefined();
  });

  it("should find the symbols of its project and the global ones", async () => {
    const { schematic } = await renderSymbolsToolbar();
    const prefix = await createInEachScope(
      client,
      schematic.project,
      async (name, project) =>
        await client.schematics.symbols.create({
          ...createSymbolPayload(name),
          project,
        }),
    );
    await screen.findByText("Gauge");
    fireEvent.change(screen.getByPlaceholderText(SEARCH), {
      target: { value: prefix },
    });
    await waitFor(() =>
      expect(shownSymbols().toSorted()).toEqual([`${prefix}_global`, `${prefix}_own`]),
    );
  });

  it("should clear the search on a click on the selected group", async () => {
    const name = uniqueName("other_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    await screen.findByText(name);
    const search = screen.getByPlaceholderText<HTMLInputElement>(SEARCH);
    fireEvent.change(search, { target: { value: "tank" } });
    await screen.findByText("Tank");
    fireEvent.click(screen.getByText(grp.name));
    await waitFor(() => expect(search.value).toBe(""));
    expect(await screen.findByText(name)).toBeDefined();
  });

  it("should start with an empty search each time the Symbols tab shows", async () => {
    await renderSymbolsToolbar();
    await screen.findByText("Gauge");
    fireEvent.change(screen.getByPlaceholderText(SEARCH), {
      target: { value: "tank" },
    });
    await screen.findByText("Tank");
    fireEvent.click(await findToolbarTab("Properties"));
    await waitFor(() => expect(screen.queryByPlaceholderText(SEARCH)).toBeNull());
    fireEvent.click(await findToolbarTab("Symbols"));
    const search = await screen.findByPlaceholderText<HTMLInputElement>(SEARCH);
    expect(search.value).toBe("");
    expect(await screen.findByText("Gauge")).toBeDefined();
  });

  it("adds a built-in symbol as a symbol node", async () => {
    const { key } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.click(await screen.findByText("Gate"));
    await waitFor(async () => {
      const retrieved = await client.schematics.retrieve(key);
      expect(retrieved.nodes).toHaveLength(1);
      expect(retrieved.nodes[0]).toMatchObject({
        name: "Gate valve",
        config: { variant: "symbol", spec: { type: "builtin", name: "gate_valve" } },
      });
    });
  });

  describe("symbol set", () => {
    const toolbarOf = (store: Store, key: string) =>
      documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar;

    it("should offer the full set first, with its groups", async () => {
      const { key, store } = await renderSymbolsToolbar();
      await screen.findByText("Gauge");
      expect(toolbarOf(store, key)?.symbolSet).toBe("full");
      expect(screen.getByText("Full").closest("button")?.className).toContain(
        "lyra--selected",
      );
      expect(screen.getByText("Sensors")).toBeDefined();
    });

    it("should show the ISO groups and the group's twin on a pick of ISO", async () => {
      const { key, store } = await renderSymbolsToolbar();
      fireEvent.click(await screen.findByText("Valves"));
      await screen.findByText("Globe");
      fireEvent.click(screen.getByText("ISO"));
      await waitFor(() =>
        expect(toolbarOf(store, key)).toMatchObject({
          symbolSet: "iso",
          selectedSymbolGroup: "iso_valves",
        }),
      );
      expect(await screen.findByText("Normally open solenoid")).toBeDefined();
      expect(screen.queryByText("Globe")).toBeNull();
      expect(screen.queryByText("Sensors")).toBeNull();
      fireEvent.click(screen.getByText("Full"));
      await waitFor(() =>
        expect(toolbarOf(store, key)).toMatchObject({
          symbolSet: "full",
          selectedSymbolGroup: "valves",
        }),
      );
    });

    it("should keep the general group in both sets", async () => {
      const { key, store } = await renderSymbolsToolbar();
      await screen.findByText("Gauge");
      fireEvent.click(screen.getByText("ISO"));
      await waitFor(() =>
        expect(toolbarOf(store, key)).toMatchObject({
          symbolSet: "iso",
          selectedSymbolGroup: "general",
        }),
      );
      expect(screen.getByText("Gauge")).toBeDefined();
    });

    it("should add an ISO symbol by its name, with no ISO in the name", async () => {
      const { key } = await renderSymbolsToolbar();
      fireEvent.click(await screen.findByText("ISO"));
      fireEvent.click(await screen.findByText("Valves"));
      fireEvent.click(await screen.findByText("Ball"));
      await waitFor(async () => {
        const retrieved = await client.schematics.retrieve(key);
        expect(retrieved.nodes).toHaveLength(1);
        expect(retrieved.nodes[0]).toMatchObject({
          name: "Ball valve",
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "iso_ball_valve" },
          },
        });
      });
    });

    it("should search only the symbols of the picked set", async () => {
      const { key } = await renderSymbolsToolbar();
      fireEvent.click(await screen.findByText("ISO"));
      const search = screen.getByPlaceholderText(SEARCH);
      fireEvent.change(search, { target: { value: "tank" } });
      const [tank] = await screen.findAllByText("Tank");
      expect(screen.getAllByText("Tank")).toHaveLength(1);
      fireEvent.click(tank);
      await waitFor(async () => {
        const retrieved = await client.schematics.retrieve(key);
        expect(retrieved.nodes[0]?.config).toMatchObject({
          spec: { type: "builtin", name: "iso_tank" },
        });
      });
    });
  });

  it("adds an instrument bubble with its tag inside it", async () => {
    const { key } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Sensors"));
    fireEvent.click(await screen.findByText("Field bubble"));
    await waitFor(async () => {
      const retrieved = await client.schematics.retrieve(key);
      expect(retrieved.nodes).toHaveLength(1);
      expect(retrieved.nodes[0]).toMatchObject({
        name: "PT 101",
        config: {
          spec: { type: "builtin", name: "instrument_bubble" },
          places: { items: [] },
        },
      });
    });
  });

  it("lists remote symbols for a remote group and adds them as symbol nodes", async () => {
    const name = uniqueName("custom_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    const { key } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText(name));
    await waitFor(async () => {
      const retrieved = await client.schematics.retrieve(key);
      expect(retrieved.nodes).toHaveLength(1);
      expect(retrieved.nodes[0]).toMatchObject({
        name,
        config: { variant: "symbol", spec: { type: "custom", key: symbols[0].key } },
      });
    });
  });

  it("should stay on the symbols tab after a click adds a custom symbol", async () => {
    const name = uniqueName("custom_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    const { key, store } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText(name));
    await waitFor(async () =>
      expect((await client.schematics.retrieve(key)).nodes).toHaveLength(1),
    );
    expect(
      documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
        .selectedTab,
    ).toBe("symbols");
    expect(screen.getByText(name)).toBeDefined();
  });

  it("should open the symbol editor from a group's Create symbol cell", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText("Create symbol"));
    expect(await screen.findByText(SYMBOL_FILE_DROP_PROMPT)).toBeDefined();
  });

  it("should import symbols into the group from the editor of a new symbol", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    const picker = interceptFilePicker();
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText("Create symbol"));
    fireEvent.click(await screen.findByRole("button", { name: "Import symbol" }));
    await waitFor(() => expect(screen.queryByText(SYMBOL_FILE_DROP_PROMPT)).toBeNull());
    const name = uniqueName("imported_sym");
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([fakePickedFile(`${name}.json`, createLegacySymbolFile(name))]);
    expect(await screen.findByText(name)).toBeDefined();
  });

  it("deletes a remote symbol through the context menu", async () => {
    const name = uniqueName("del_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.contextMenu(await screen.findByText(name));
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${name}?`);
    fireEvent.click(findButton("Delete"));
    await waitFor(async () => {
      await expect(
        client.schematics.symbols.retrieve(symbols[0].key),
      ).rejects.toSatisfy((e) => NotFoundError.matches(e));
    });
  });

  it("offers Reload Console from a remote symbol's context menu", async () => {
    const name = uniqueName("reload_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.contextMenu(await screen.findByText(name));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("exports a remote symbol as JSON through its context menu", async () => {
    const downloads = captureBrowserDownloads();
    const name = uniqueName("exp_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.contextMenu(await screen.findByText(name));
    fireEvent.click(await screen.findByText("Export"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${name}.json`);
    const contents = JSON.parse(
      new TextDecoder().decode(await downloads.blobs[0].arrayBuffer()),
    );
    expect(contents).toMatchObject({ name, type: "schematic_symbol" });
    expect(contents.data.drawing.markup).toBe(symbols[0].data.drawing.markup);
  });

  it("exports a remote group as a zip through its context menu", async () => {
    const downloads = captureBrowserDownloads();
    const names = [uniqueName("sym_a"), uniqueName("sym_b")];
    const { grp } = await createRemoteSymbolGroup(names);
    await renderSymbolsToolbar();
    fireEvent.contextMenu(await screen.findByText(grp.name));
    fireEvent.click(await screen.findByText("Export"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${grp.name}.zip`);
    // Zip entry names are stored uncompressed, so the archive names its own files.
    const archive = new TextDecoder().decode(await downloads.blobs[0].arrayBuffer());
    expect(archive.startsWith("PK")).toBe(true);
    expect(archive).toContain("manifest.json");
    names.forEach((name) => expect(archive).toContain(`${name.toLowerCase()}.json`));
  });

  it("renames a remote group in place through its context menu", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar();
    const name = await screen.findByText(grp.name);
    fireEvent.contextMenu(name);
    fireEvent.click(await screen.findByText("Rename"));
    await waitFor(() => expect(name.getAttribute("contenteditable")).toBe("true"));
    const renamed = uniqueName("renamed_grp");
    name.innerText = renamed;
    fireEvent.keyDown(name, { key: "Enter" });
    await waitFor(async () => {
      expect((await client.groups.retrieve({ key: grp.key })).name).toBe(renamed);
    });
  });

  it("renames a remote symbol in place through its context menu", async () => {
    const name = uniqueName("ren_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    const label = await screen.findByText(name);
    fireEvent.contextMenu(label);
    fireEvent.click(await screen.findByText("Rename"));
    await waitFor(() => expect(label.getAttribute("contenteditable")).toBe("true"));
    const renamed = uniqueName("renamed_sym");
    label.innerText = renamed;
    fireEvent.keyDown(label, { key: "Enter" });
    await waitFor(async () =>
      expect((await client.schematics.symbols.retrieve(symbols[0].key)).name).toBe(
        renamed,
      ),
    );
  });

  it("offers no context menu for built-in symbol groups", async () => {
    await renderSymbolsToolbar();
    fireEvent.contextMenu(await screen.findByText("Valves"));
    await act(async () => {});
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });

  const openDuplicateTo = async (): Promise<HTMLElement> => {
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.contextMenu(await screen.findByText("Ball"));
    fireEvent.click(await screen.findByText("Duplicate to"));
    return await screen.findByLabelText("Duplicate to");
  };

  const findCopy = async (grp: group.Key): Promise<schematic.symbol.Symbol> =>
    await waitFor(async () => {
      const [copy] = await client.schematics.symbols.retrieve({ groups: [grp] });
      if (copy == null) throw new Error("no copy yet");
      return copy;
    });

  it("duplicates a built-in symbol into a custom group and opens the copy", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    const { key, store } = await renderSymbolsToolbar();
    fireEvent.click(within(await openDuplicateTo()).getByText(grp.name));
    const copy = await findCopy(grp.key);
    expect(copy.name).toBe("Ball (copy)");
    expect(copy.data).toEqual(Schematic.Node.BUILTINS.get("ball_valve"));
    await waitFor(() =>
      expect(
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
          .selectedSymbolGroup,
      ).toBe(grp.key),
    );
    expect(await screen.findByDisplayValue("Ball (copy)")).toBeDefined();
  });

  it("should list the folders of its project and the global ones", async () => {
    const { schematic } = await renderSymbolsToolbar();
    const prefix = await createInEachScope(
      client,
      schematic.project,
      async (name, owner) =>
        await client.groups.create({
          scope: "schematic_symbol",
          name,
          parent: owner == null ? undefined : project.resourceID(owner),
        }),
    );
    await screen.findByText(`${prefix}_own`);
    await screen.findByText(`${prefix}_global`);
    expect(screen.queryByText(`${prefix}_other`)).toBeNull();
    const menu = within(await openDuplicateTo());
    expect(menu.getByText(`${prefix}_own`)).toBeDefined();
    expect(menu.getByText(`${prefix}_global`)).toBeDefined();
    expect(menu.queryByText(`${prefix}_other`)).toBeNull();
  });

  it("duplicates a built-in symbol into a group it creates", async () => {
    await renderSymbolsToolbar();
    fireEvent.click(within(await openDuplicateTo()).getByText("Create folder…"));
    const input = await screen.findByPlaceholderText<HTMLInputElement>("Name");
    const name = uniqueName("dup_grp");
    fireEvent.change(input, { target: { value: name } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    const created = await waitFor(async () => {
      const [found] = await client.groups.retrieve({ searchTerm: name });
      if (found?.name !== name) throw new Error(`group ${name} not created`);
      return found;
    });
    expect(created.scope).toBe("schematic_symbol");
    expect((await findCopy(created.key)).name).toBe("Ball (copy)");
  });

  it("duplicates a built-in symbol found by search", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar();
    await screen.findByText("Gauge");
    fireEvent.change(screen.getByPlaceholderText(SEARCH), {
      target: { value: "ball" },
    });
    fireEvent.contextMenu(await screen.findByText("Ball"));
    fireEvent.click(await screen.findByText("Duplicate to"));
    const menu = await screen.findByLabelText("Duplicate to");
    fireEvent.click(within(menu).getByText(grp.name));
    expect((await findCopy(grp.key)).name).toBe("Ball (copy)");
    await waitFor(() =>
      expect(screen.getByPlaceholderText<HTMLInputElement>(SEARCH).value).toBe(""),
    );
    expect(await screen.findByDisplayValue("Ball (copy)")).toBeDefined();
  });

  it("offers the remote symbol menu in search results", async () => {
    const name = uniqueName("found_sym");
    await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    await screen.findByText("Gauge");
    fireEvent.change(screen.getByPlaceholderText(SEARCH), {
      target: { value: name },
    });
    fireEvent.contextMenu(await screen.findByText(name));
    expect(await screen.findByText("Edit")).toBeDefined();
  });

  it("offers no Duplicate to for a built-in with no symbol spec", async () => {
    await renderSymbolsToolbar();
    fireEvent.contextMenu(await screen.findByText("Gauge"));
    expect(await screen.findByText("Reload Console")).toBeDefined();
    expect(screen.queryByText("Duplicate to")).toBeNull();
  });

  it("should create a symbol group through Create folder and select it", async () => {
    const { key, store } = await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Create folder"));
    const input = await screen.findByPlaceholderText<HTMLInputElement>("Name");
    const name = uniqueName("new_grp");
    fireEvent.change(input, { target: { value: name } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    const [created] = await waitFor(async () => {
      const found = await client.groups.retrieve({ searchTerm: name });
      if (found[0]?.name !== name) throw new Error(`group ${name} not created`);
      return found;
    });
    expect(created.scope).toBe("schematic_symbol");
    expect(created.parent).toBeUndefined();
    await waitFor(() =>
      expect(
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
          .selectedSymbolGroup,
      ).toBe(created.key),
    );
    expect(await screen.findByText("Create symbol")).toBeDefined();
    expect(
      documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
        .selectedSymbolGroup,
    ).toBe(created.key);
  });

  it("should offer an import of a group in the Create folder dialog", async () => {
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Create folder"));
    await screen.findByPlaceholderText("Name");
    fireEvent.click(screen.getByRole("button", { name: "Import folder" }));
    expect(await screen.findByText(GROUP_IMPORT_PROMPT)).toBeDefined();
    expect(screen.queryByPlaceholderText("Name")).toBeNull();
  });
});

const DraggableToolbar = (): ReactElement =>
  createElement(HaulProvider, null, createElement(TabToolbar));

// The toolbar fills its parent, so each half gets its own height and the canvas draws.
const ToolbarOnCanvas = (): ReactElement =>
  createElement(
    HaulProvider,
    null,
    createElement("div", { style: { height: 400 } }, createElement(TabContent)),
    createElement("div", { style: { height: 400 } }, createElement(TabToolbar)),
  );

const layer = (): Element | null => document.querySelector(".lyra-haul__layer");

describe("Schematic toolbar Symbols drag preview", () => {
  it("should picture a symbol as its drawing with its corner on the pointer", async () => {
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    const dataTransfer = new DataTransfer();
    const setDragImage = vi.spyOn(dataTransfer, "setDragImage");
    fireEvent.dragStart(await screen.findByText("Polygon"), { dataTransfer });
    const path = layer()?.querySelector(".pluto-polygon path");
    expect(path?.getAttribute("fill")).toBe("var(--pluto-gray-l1)");
    expect(layer()?.querySelector(".lyra-haul-preview")).toBeNull();
    expect(setDragImage).toHaveBeenCalledWith(layer(), 18, 18);
  });

  it("should picture a remote symbol as its drawing", async () => {
    const name = uniqueName("custom_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.dragStart(await screen.findByText(name), {
      dataTransfer: new DataTransfer(),
    });
    expect(layer()?.querySelector(".pluto-custom-drawing")).toBeInstanceOf(Element);
    expect(layer()?.textContent).toBe("");
  });

  it("should picture a built-in symbol as a built-in drawing", async () => {
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.dragStart(await screen.findByText("Gate"), {
      dataTransfer: new DataTransfer(),
    });
    expect(layer()?.querySelector(".pluto-symbol__drawing")).toBeInstanceOf(Element);
    expect(layer()?.querySelector(".pluto-custom-drawing")).toBeNull();
  });

  it.each([
    ["T junction", 3],
    ["Cross junction", 4],
    ["Olet tee", 3],
    ["Block tee", 4],
  ])("should keep the open arms of a %s when a drag starts", async (name, arms) => {
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    fireEvent.click(await screen.findByText("Fittings"));
    const label = await screen.findByText(name);
    const icon = label.closest('[draggable="true"]')?.querySelector("svg");
    expect(icon?.querySelectorAll(".pluto-lines__core")).toHaveLength(arms);
    fireEvent.dragStart(label, { dataTransfer: new DataTransfer() });
    const drag = layer()?.querySelector("svg");
    expect(drag?.getAttribute("width")).toBe(String(Schematic.Node.JUNCTION_SIZE));
    expect(drag?.innerHTML).toBe(icon?.innerHTML);
  });

  it("should picture a valve inside the box that its node keeps", async () => {
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.dragStart(await screen.findByText("Gate"), {
      dataTransfer: new DataTransfer(),
    });
    const frame = layer()?.querySelector<HTMLElement>(".pluto-custom-drawing__frame");
    expect(frame).toBeInstanceOf(HTMLElement);
    const box = frame!.getBoundingClientRect();
    const svg = frame!.querySelector("svg")!.getBoundingClientRect();
    // The drawing sits inside the box, at its anchor, as on a dropped node.
    expect(svg.width).toBeLessThan(box.width);
    expect(svg.left).toBeGreaterThan(box.left);
  });

  it("should paint the looks of a remote symbol in its picture", async () => {
    const grp = await client.groups.create({
      scope: "schematic_symbol",
      name: uniqueName("remote_grp"),
    });
    const name = uniqueName("painted_sym");
    const payload = createSymbolPayload(name);
    await client.schematics.symbols.create({
      ...payload,
      group: grp.key,
      data: {
        ...payload.data,
        parts: [{ key: "body", name: "Body", selectors: ["#body"] }],
        looks: [
          {
            key: "fill",
            part: "body",
            fill: {
              type: "color",
              value: { type: "fixed", value: color.construct("#ff0000") },
            },
          },
        ],
      },
    });
    await renderSchematic(DraggableToolbar, { sessionState: { editable: true } });
    fireEvent.click(await screen.findByText(grp.name));
    await screen.findByText(name);
    await waitFor(() =>
      expect(
        document.querySelector(".pluto-custom-drawing #body")?.getAttribute("fill"),
      ).toBe("#ff0000"),
    );
    fireEvent.dragStart(await screen.findByText(name), {
      dataTransfer: new DataTransfer(),
    });
    const body = layer()?.querySelector(".pluto-custom-drawing #body");
    expect(body?.getAttribute("fill")).toBe("#ff0000");
  });
});

describe("Schematic toolbar Symbols preview", () => {
  it("should draw a built-in symbol as a symbol node draws it", async () => {
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Valves"));
    await screen.findByText("Gate");
    expect(
      document.querySelector(".pluto-symbol .pluto-symbol__drawing"),
    ).toBeInstanceOf(Element);
  });

  const previewOf = (name: string): { box: HTMLElement; drawing: HTMLElement } => {
    const cell = screen.getByText(name).closest(".console-schematic-symbols__button");
    const box = cell?.querySelector<HTMLElement>(".console-schematic-preview__box");
    const drawing = box?.querySelector<HTMLElement>(
      ".console-schematic-preview__drawing",
    );
    if (box == null || drawing == null) throw new Error(`no preview for ${name}`);
    return { box, drawing };
  };

  const near = (a: number, b: number): void =>
    expect(Math.abs(a - b)).toBeLessThanOrEqual(1);

  it("should draw a symbol that fits its cell at its size on the canvas", async () => {
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Valves"));
    await screen.findByText("Ball");
    await waitFor(() => {
      const { drawing } = previewOf("Ball");
      const shown = drawing.getBoundingClientRect();
      expect(shown.width).toBeGreaterThan(0);
      near(shown.width, drawing.offsetWidth);
      near(shown.height, drawing.offsetHeight);
    });
  });

  it("should shrink a drawing too big for its cell as a whole, on the cell's bottom", async () => {
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText("Vessels"));
    await screen.findByText("Tank");
    await waitFor(() => {
      const { box, drawing } = previewOf("Tank");
      const cell = box.getBoundingClientRect();
      const shown = drawing.getBoundingClientRect();
      expect(shown.width).toBeGreaterThan(0);
      expect(shown.height).toBeLessThan(drawing.offsetHeight);
      const scale = shown.height / drawing.offsetHeight;
      near(shown.width, drawing.offsetWidth * scale);
      expect(shown.left).toBeGreaterThanOrEqual(cell.left);
      expect(shown.right).toBeLessThanOrEqual(cell.right);
      expect(shown.top).toBeGreaterThanOrEqual(cell.top);
      near(cell.bottom - shown.bottom, parseFloat(getComputedStyle(box).paddingBottom));
    });
  });

  it("should draw a remote symbol as a symbol node draws it", async () => {
    const name = uniqueName("custom_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar();
    fireEvent.click(await screen.findByText(grp.name));
    await screen.findByText(name);
    await waitFor(() =>
      expect(
        document.querySelector(".pluto-symbol--custom .pluto-custom-drawing"),
      ).toBeInstanceOf(Element),
    );
  });
});

describe("Schematic toolbar Symbols drag", () => {
  it("should haul a built-in symbol as a symbol node", async () => {
    const { store } = await renderSchematic(DraggableToolbar, {
      sessionState: { editable: true },
    });
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.dragStart(await screen.findByText("Gate"), {
      dataTransfer: new DataTransfer(),
    });
    expect(store.getState()[Session.Haul.SLICE_NAME].state.items).toMatchObject([
      {
        data: {
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "gate_valve" },
          },
        },
      },
    ]);
  });

  it("should save a symbol to Recent when a drop places it on the schematic", async () => {
    const { key, store } = await renderSchematic(ToolbarOnCanvas, {
      sessionState: { editable: true },
      additionalRegistry: STUB_REGISTRY,
      visible: true,
    });
    fireEvent.click(await screen.findByText("Valves"));
    const gate = await screen.findByText("Gate");
    const pane = await waitFor(getPane);
    const { left, top, width, height } = pane.getBoundingClientRect();
    const dataTransfer = new DataTransfer();
    const pointer = {
      clientX: left + width / 2,
      clientY: top + height / 2,
      dataTransfer,
    };
    await act(async () => {
      fireEvent.dragStart(gate, { dataTransfer });
      fireEvent.dragOver(pane, pointer);
      fireEvent.drop(pane, pointer);
    });
    await waitFor(async () =>
      expect((await client.schematics.retrieve(key)).nodes).toHaveLength(1),
    );
    expect(savedRecent(store)).toEqual(["gate_valve"]);
  });

  it("should not save a symbol to Recent when its drag ends off the schematic", async () => {
    const { store } = await renderSchematic(DraggableToolbar, {
      sessionState: { editable: true },
    });
    const gauge = await screen.findByText("Gauge");
    const dataTransfer = new DataTransfer();
    await act(async () => {
      fireEvent.dragStart(gauge, { dataTransfer });
      fireEvent.dragEnd(gauge, { dataTransfer });
    });
    expect(savedRecent(store)).toEqual([]);
  });

  it("should haul a remote symbol as a symbol node", async () => {
    const name = uniqueName("custom_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    const { store } = await renderSchematic(DraggableToolbar, {
      sessionState: { editable: true },
    });
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.dragStart(await screen.findByText(name), {
      dataTransfer: new DataTransfer(),
    });
    expect(store.getState()[Session.Haul.SLICE_NAME].state.items).toMatchObject([
      {
        data: {
          name,
          config: {
            variant: "symbol",
            spec: { type: "custom", key: symbols[0].key },
          },
        },
      },
    ]);
  });
});

describe("schematic/toolbar/Symbols permissions", () => {
  const READS = [
    schematicClient.TYPE_RESOURCE_ID,
    schematicClient.symbol.TYPE_RESOURCE_ID,
    group.TYPE_RESOURCE_ID,
    project.TYPE_RESOURCE_ID,
    panel.TYPE_RESOURCE_ID,
    label.TYPE_RESOURCE_ID,
    ranger.TYPE_RESOURCE_ID,
    channel.TYPE_RESOURCE_ID,
  ];

  const createEditor = async (grants: Grants = {}) =>
    await createTestClientWithGrants(client, {
      ...grants,
      retrieve: READS,
      update: [schematicClient.TYPE_RESOURCE_ID],
    });

  it("should withhold the creation actions from an editor who cannot add symbols", async () => {
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar(await createEditor());
    fireEvent.click(await screen.findByText(grp.name));
    // The empty state shows once the group's symbols load, so the absences below are
    // read after the grid settles.
    expect(await screen.findByText("No symbols found")).toBeDefined();
    expect(screen.queryByText("Create symbol")).toBeNull();
    expect(screen.queryByText("Create folder")).toBeNull();
  });

  it("should withhold symbol and group rename from an editor who cannot update them", async () => {
    const name = uniqueName("gated_sym");
    const { grp, symbols } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar(await createEditor());
    fireEvent.contextMenu(await screen.findByText(grp.name));
    // Export is ungated, so its presence proves the menu resolved before the absences
    // below are read.
    expect(await screen.findByText("Export")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(countEditableText(List.itemNameID(grp.key))).toBe(0);
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.contextMenu(await screen.findByText(name));
    expect(await screen.findByText("Edit")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(countEditableText(List.itemNameID(symbols[0].key))).toBe(0);
  });

  it("should offer the creation actions to an editor who may add symbols", async () => {
    const editor = await createEditor({
      create: [group.TYPE_RESOURCE_ID, schematicClient.symbol.TYPE_RESOURCE_ID],
    });
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar(editor);
    expect(await screen.findByText("Create folder")).toBeDefined();
    fireEvent.click(await screen.findByText(grp.name));
    expect(await screen.findByText("Create symbol")).toBeDefined();
  });

  it("should withhold Duplicate to from an editor who cannot add symbols", async () => {
    await renderSymbolsToolbar(await createEditor());
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.contextMenu(await screen.findByText("Ball"));
    expect(await screen.findByText("Reload Console")).toBeDefined();
    expect(screen.queryByText("Duplicate to")).toBeNull();
  });

  it("should withhold Create folder from an editor who cannot add groups", async () => {
    await renderSymbolsToolbar(
      await createEditor({ create: [schematicClient.symbol.TYPE_RESOURCE_ID] }),
    );
    fireEvent.click(await screen.findByText("Valves"));
    fireEvent.contextMenu(await screen.findByText("Ball"));
    fireEvent.click(await screen.findByText("Duplicate to"));
    await screen.findByLabelText("Duplicate to");
    expect(screen.queryByText("Create folder…")).toBeNull();
  });

  const openSymbolMenu = async (as: Synnax) => {
    const name = uniqueName("perm_sym");
    const { grp } = await createRemoteSymbolGroup([name]);
    await renderSymbolsToolbar(as);
    fireEvent.click(await screen.findByText(grp.name));
    fireEvent.contextMenu(await screen.findByText(name));
  };

  const openGroupMenu = async (as: Synnax) => {
    const { grp } = await createRemoteSymbolGroup([]);
    await renderSymbolsToolbar(as);
    fireEvent.contextMenu(await screen.findByText(grp.name));
  };

  const DELETES = [
    {
      name: "a symbol",
      open: openSymbolMenu,
      id: schematicClient.symbol.TYPE_RESOURCE_ID,
    },
    { name: "a group", open: openGroupMenu, id: group.TYPE_RESOURCE_ID },
  ];

  it.each(DELETES)(
    "should withhold Delete on $name from an editor who cannot delete it",
    async ({ open }) => {
      await open(await createEditor());
      expect(await screen.findByText("Export")).toBeTruthy();
      expect(screen.queryByText("Delete")).toBeNull();
    },
  );

  it.each(DELETES)(
    "should offer Delete on $name to an editor who may delete it",
    async ({ open, id }) => {
      await open(await createEditor({ delete: [id] }));
      expect(await screen.findByText("Delete")).toBeTruthy();
    },
  );
});
