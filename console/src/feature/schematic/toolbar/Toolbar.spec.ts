// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { Schematic } from "@synnaxlabs/pluto";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  client,
  createActiveBinding,
  createSymbolPayload,
  createValveNode,
  findToolbarTab,
  pickSymbol,
  preloadTab,
  renderSchematic,
  renderSelected,
  retrieveConfigs,
  retrieveNames,
  TabToolbar,
} from "@/feature/schematic/testutil";
import { getSwitch } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { captureBrowserDownloads, getIconButton } from "@/testutil";

afterEach(() => {
  vi.restoreAllMocks();
});

await preloadTab();

describe("Toolbar", () => {
  describe("when the schematic is not editable", () => {
    it("should show a viewer only the header, with no invitation to edit", async () => {
      const name = uniqueName("toolbar");
      await renderSchematic(TabToolbar, {
        schematic: { name },
        as: await new RoleClients(client).get("Viewer"),
      });
      const header = await screen.findByRole("banner");
      expect(await within(header).findByText(`${name} is not editable`)).toBeTruthy();
      expect(screen.queryByText("Enable editing")).toBeNull();
    });

    it("prompts to enable editing and flips the editable state on click", async () => {
      const name = uniqueName("toolbar");
      const { key, store } = await renderSchematic(TabToolbar, {
        schematic: { name },
        sessionState: { editable: false },
      });
      await screen.findByText(`${name} is not editable`);
      fireEvent.click(await screen.findByText("Enable editing"));
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.editable,
        ).toBe(true),
      );
      expect(await screen.findByPlaceholderText("Search symbols")).toBeDefined();
    });

    it("flips the editable state from the release-control prompt when control is acquired", async () => {
      const name = uniqueName("toolbar");
      const { key, store } = await renderSchematic(TabToolbar, {
        schematic: { name },
        sessionState: {
          editable: false,
          control: { authority: 1, status: "acquired" },
        },
      });
      fireEvent.click(await screen.findByText("Release control and enable editing"));
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.editable,
        ).toBe(true),
      );
    });
  });

  describe("when the schematic is editable", () => {
    it("switches to the properties tab and shows the empty selection hint", async () => {
      const { key, store } = await renderSchematic(TabToolbar, {
        sessionState: { editable: true },
      });
      fireEvent.click(await screen.findByText("Properties"));
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar
            .selectedTab,
        ).toBe("properties"),
      );
      expect(
        await screen.findByText(
          "Select a schematic element to configure its properties",
        ),
      ).toBeDefined();
    });

    it("switches to the control tab and updates the legend visibility", async () => {
      const { key, store } = await renderSchematic(TabToolbar, {
        sessionState: { editable: true },
      });
      fireEvent.click(await findToolbarTab("Control"));
      await screen.findByText("Control authority");
      const switchInput = getSwitch("Show control state legend");
      expect(
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.legend.visible,
      ).toBe(true);
      fireEvent.click(switchInput);
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.legend
            .visible,
        ).toBe(false),
      );
    });
  });

  describe("export", () => {
    it("downloads the schematic as a typed JSON export", async () => {
      const downloads = captureBrowserDownloads();
      const name = uniqueName("export");
      const { result } = await renderSchematic(TabToolbar, {
        schematic: { name },
        sessionState: { editable: true },
      });
      await screen.findByText(name);
      fireEvent.click(getIconButton(result.baseElement, "export"));
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toBe(`${name}.json`);
      const contents = JSON.parse(
        new TextDecoder().decode(await downloads.blobs[0].arrayBuffer()),
      );
      // The Core serializes the schematic into the flat imex envelope: numeric version,
      // and the resource key is dropped.
      expect(contents).toMatchObject({ name, type: "schematic", version: 14 });
    });
  });

  describe("naming the selection", () => {
    const renderLine = async (name: string) =>
      await renderSchematic(TabToolbar, {
        schematic: {
          nodes: ["n1", "n2"].map((key) => ({
            key,
            position: { x: 0, y: 0 },
            config: createValveNode(),
          })),
          edges: [
            {
              key: "e1",
              name,
              source: { node: "n1", param: "out" },
              target: { node: "n2", param: "in" },
              config: schematic.edgeConfigZ.parse({ variant: "pipe" }),
            },
          ],
        },
        sessionState: {
          editable: true,
          selected: ["e1"],
          toolbar: {
            selectedTab: "properties",
            selectedSymbolGroup: "general",
            symbolSet: "full",
            changing: false,
          },
        },
      });

    it("should show the name of a selected line", async () => {
      await renderLine("N2 supply");
      expect(await screen.findByText("N2 supply")).toBeDefined();
    });

    it("should show no name for a selected line that has none", async () => {
      const { schematic: created } = await renderLine("");
      await screen.findByText(created.name);
      expect(document.querySelectorAll(".lyra-breadcrumb__segment")).toHaveLength(1);
    });
  });

  describe("changing symbols", () => {
    it("keeps the settings and bindings the new symbol accepts", async () => {
      const active = await createActiveBinding();
      const { key } = await renderSelected(
        { n1: createValveNode({ orientation: "top", states: [active] }) },
        { n1: "OX-1" },
      );
      expect(await screen.findByText("Valve")).toBeDefined();
      await pickSymbol("Solenoid");
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).n1).toMatchObject({
          variant: "symbol",
          spec: { type: "builtin", name: "solenoid_valve" },
          orientation: "top",
          states: [active],
        }),
      );
      expect(await retrieveNames(key)).toEqual({ n1: "OX-1" });
    });

    it("opens the symbols tab to pick the new symbol", async () => {
      const { key, store } = await renderSelected({ n1: createValveNode() });
      fireEvent.click(await screen.findByLabelText("Change symbol"));
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar,
        ).toMatchObject({ selectedTab: "symbols", changing: true }),
      );
      expect(await screen.findByText("Changing Valve")).toBeDefined();
      expect(screen.queryByLabelText("Change symbol")).toBeNull();
    });

    // isMarked returns whether the symbols tab marks the item of the built-in symbol
    // with the key as current. It searches for the name, which other symbols may share.
    const isMarked = async (key: string, name: string): Promise<boolean> => {
      fireEvent.click(await screen.findByLabelText("Change symbol"));
      const symbols = await waitFor(() => {
        const el = document.querySelector<HTMLElement>(".console-schematic__symbols");
        assertDefined(el);
        return el;
      });
      fireEvent.change(screen.getByPlaceholderText("Search symbols"), {
        target: { value: name },
      });
      const named = await within(symbols).findAllByText(name, { selector: "small" });
      const item = named.map((el) => el.parentElement).find((el) => el?.id === key);
      assertDefined(item);
      return item.classList.contains("lyra--selected");
    };

    it("marks the current symbol in the symbols tab", async () => {
      await renderSelected({
        n1: createValveNode({ spec: { type: "builtin", name: "solenoid_valve" } }),
      });
      expect(await isMarked("solenoid_valve", "Solenoid")).toBe(true);
    });

    it("marks the item that the alias of the symbol stands for", async () => {
      await renderSelected({ n1: createValveNode() });
      expect(await isMarked("gate_valve", "Gate")).toBe(true);
    });

    it("changes the symbol without adding one", async () => {
      const { key } = await renderSelected({ n1: createValveNode() });
      await pickSymbol("Solenoid");
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).n1).toMatchObject({
          spec: { type: "builtin", name: "solenoid_valve" },
        }),
      );
      expect(Object.keys(await retrieveConfigs(key))).toEqual(["n1"]);
    });

    it("leaves the symbols unchanged on cancel", async () => {
      const { key, store } = await renderSelected({ n1: createValveNode() });
      fireEvent.click(await screen.findByLabelText("Change symbol"));
      fireEvent.click(await screen.findByLabelText("Cancel symbol change"));
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar,
        ).toMatchObject({ selectedTab: "properties", changing: false }),
      );
      expect((await retrieveConfigs(key)).n1).toMatchObject({
        spec: { type: "builtin", name: "valve" },
      });
    });

    it("renames a symbol that still has the default name of the old one", async () => {
      const { key } = await renderSelected({ n1: createValveNode() }, { n1: "Valve" });
      await pickSymbol("Solenoid");
      await waitFor(async () =>
        expect(await retrieveNames(key)).toEqual({ n1: "Solenoid" }),
      );
    });

    it("changes every selected symbol", async () => {
      const { key } = await renderSelected({
        n1: createValveNode(),
        n2: createValveNode({ spec: { type: "builtin", name: "cap" } }),
      });
      expect(await screen.findByText("Mixed")).toBeDefined();
      await pickSymbol("Ball");
      const ball = { type: "builtin", name: "ball_valve" };
      await waitFor(async () => {
        const configs = await retrieveConfigs(key);
        expect([configs.n1, configs.n2]).toMatchObject([
          { spec: ball },
          { spec: ball },
        ]);
      });
    });

    it("changes a symbol to a custom symbol", async () => {
      const symbol = await client.schematics.symbols.create(
        createSymbolPayload(uniqueName("custom")),
      );
      const { key } = await renderSelected({ n1: createValveNode() }, { n1: "Valve" });
      await pickSymbol(symbol.name);
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).n1).toMatchObject({
          variant: "symbol",
          spec: { type: "custom", key: symbol.key },
        }),
      );
      expect(await retrieveNames(key)).toEqual({ n1: symbol.name });
    });

    it("names the custom symbol that a symbol node draws", async () => {
      const symbol = await client.schematics.symbols.create(
        createSymbolPayload(uniqueName("custom")),
      );
      await renderSelected({
        n1: createValveNode({ spec: { type: "custom", key: symbol.key } }),
      });
      expect(await screen.findByText(symbol.name, { selector: "p" })).toBeDefined();
    });

    it("names and changes a built-in that no older variant draws", async () => {
      const { key } = await renderSelected(
        {
          n1: createValveNode({
            spec: { type: "builtin", name: "normally_open_solenoid_valve" },
          }),
        },
        { n1: "Normally open solenoid" },
      );
      expect(
        await screen.findByText("Normally open solenoid", { selector: "p" }),
      ).toBeDefined();
      await pickSymbol("Solenoid");
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).n1).toMatchObject({
          spec: { type: "builtin", name: "solenoid_valve" },
        }),
      );
      expect(await retrieveNames(key)).toEqual({ n1: "Solenoid" });
    });

    it("names a symbol that the Core does not have as missing", async () => {
      await renderSelected({
        n1: createValveNode({ spec: { type: "missing", key: "gone" } }),
      });
      expect(
        await screen.findByText("Missing symbol", { selector: "p" }),
      ).toBeDefined();
    });

    it("shows no symbol picker when only a group box is selected", async () => {
      await renderSelected({
        g1: Schematic.Node.createConfig({ variant: "group_box" }),
      });
      await screen.findByText("Properties");
      expect(screen.queryByLabelText("Change symbol")).toBeNull();
    });
  });

  describe("naming a selected symbol", () => {
    it("should show the name of a selected symbol, not its label text", async () => {
      await renderSelected(
        { n1: createValveNode({ label: { text: "VV-2" } }) },
        { n1: "Vent valve" },
      );
      expect(await screen.findByText("Vent valve")).toBeDefined();
      expect(screen.queryByText("VV-2")).toBeNull();
    });

    it("should show no name for a selected symbol that has none", async () => {
      const { schematic: created } = await renderSelected({ n1: createValveNode() });
      await screen.findByText(created.name);
      expect(document.querySelectorAll(".lyra-breadcrumb__segment")).toHaveLength(1);
    });
  });
});
