// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as clientColor, schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { Schematic as PSchematic } from "@synnaxlabs/pluto";
import { color, location, TimeSpan } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import {
  client,
  createSymbolPayload,
  preloadTab,
  renderSchematic,
  TabToolbar,
} from "@/feature/schematic/testutil";
import { getHexInput, getSwatches } from "@/platform/multiedit/testutil";
import { Session } from "@/session";
import { CaptureStatuses, getIconButton, getInputByItemLabel } from "@/testutil";

const createValveConfig = (): Record<string, unknown> =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
    label: { label: "Valve" },
  });

const createValveNodeConfig = (): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
  });

interface RenderPropertiesParams {
  nodeKeys: string[];
  sessionState?: Partial<Session.Schematic.State>;
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
  createConfig?: (key: string) => Record<string, unknown>;
  /** The group of each grouped node, by node key. */
  parents?: Record<string, string>;
  /** The keys of the locked nodes. */
  locked?: string[];
}

const renderProperties = async ({
  nodeKeys,
  sessionState,
  onStatuses = () => {},
  createConfig = createValveConfig,
  parents = {},
  locked = [],
}: RenderPropertiesParams) => {
  const Harness = (): ReactElement => (
    <>
      <TabToolbar />
      <CaptureStatuses onStatuses={onStatuses} />
    </>
  );
  return await renderSchematic(Harness, {
    schematic: {
      nodes: nodeKeys.map((key) => ({
        key,
        position: { x: 0, y: 0 },
        config: schematic.nodeConfigZ.parse(createConfig(key)),
        parent: parents[key],
        locked: locked.includes(key),
      })),
    },
    sessionState: {
      editable: true,
      selected: nodeKeys,
      toolbar: {
        selectedTab: "properties",
        selectedSymbolGroup: "general",
        changing: false,
      },
      ...sessionState,
    },
  });
};

const createBoxConfig = (): Record<string, unknown> =>
  PSchematic.Node.createConfig({ variant: "box" });

const createLineNodeConfig = (): Record<string, unknown> =>
  PSchematic.Node.createConfig({ variant: "line" });

const RED = "#ff0000";
const GREEN = "#00ff00";
const BLUE = "#0000ff";

const setRoleColor = (label: string, hex: string): void => {
  fireEvent.change(getHexInput(label), { target: { value: hex.slice(1) } });
};

// Picks Auto in the role control's picker.
const clearRoleColor = (label: string): void => {
  const swatch = getHexInput(label)
    .closest(".lyra-color-input")
    ?.querySelector<HTMLElement>(".lyra-color-swatch");
  assertDefined(swatch);
  fireEvent.click(swatch);
  fireEvent.click(screen.getByLabelText("Auto"));
};

// fixedHexOf reads a color that a reference field stores as a fixed reference.
const fixedHexOf = (value: unknown): string | undefined => {
  if (value == null) return undefined;
  const ref = clientColor.refZ.parse(value);
  if (ref.type !== "fixed") throw new Error("expected a fixed color");
  return color.hex(ref.value);
};

const fixed = (hex: string): clientColor.Ref => ({
  type: "fixed",
  value: color.construct(hex),
});

const retrieveConfig = async (
  key: string,
  nodeKey: string,
): Promise<Record<string, unknown>> => {
  const retrieved = await client.schematics.retrieve(key);
  return client.schematics.configsOf(retrieved)[nodeKey];
};

const pollBothOrientations = async (key: string, rotated: string): Promise<void> => {
  await expect
    .poll(async () => {
      const [n1, n2] = await Promise.all([
        retrieveConfig(key, "n1"),
        retrieveConfig(key, "n2"),
      ]);
      return { n1: n1.orientation, n2: n2.orientation };
    })
    .toEqual({ n1: rotated, n2: rotated });
};

preloadTab();

describe("Schematic toolbar Properties", () => {
  describe("single selection", () => {
    it("writes label edits back to the schematic config and the breadcrumb", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createValveNodeConfig,
      });
      fireEvent.click(await screen.findByRole("tab", { name: "Style" }));
      const input = getInputByItemLabel(result.container, "Text");
      fireEvent.change(input, { target: { value: "Main Valve" } });
      await waitFor(async () => {
        const config = await retrieveConfig(key, "n1");
        expect(config.label).toMatchObject({ label: "Main Valve" });
      });
      expect(await screen.findByText("Main Valve")).toBeDefined();
    });

    it("shows an edit that another client makes to the selected element", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createValveNodeConfig,
      });
      fireEvent.click(await screen.findByRole("tab", { name: "Style" }));
      const remote = createTestClient();
      await remote.schematics.retrieve(key);
      await act(async () => {
        await remote.schematics.dispatch(
          key,
          schematic.set({
            path: ["nodes", "n1", "config", "label", "label"],
            value: "Remote",
          }),
        );
      });
      await waitFor(() =>
        expect(getInputByItemLabel(result.container, "Text").value).toBe("Remote"),
      );
    });

    it("prompts for a selection when another client removes the selected element", async () => {
      const statuses: Status.NotificationSpec[] = [];
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        onStatuses: (s) => statuses.push(...s),
        createConfig: createValveNodeConfig,
      });
      await screen.findByRole("tab", { name: "Style" });
      await waitForStreamLive(client.connection);
      const remote = createTestClient();
      await remote.schematics.retrieve(key);
      // React reports an error caught by a boundary through console.error.
      const error = vi.spyOn(console, "error");
      await act(async () => {
        await remote.schematics.dispatch(key, schematic.removeNode({ key: "n1" }));
      });
      expect(
        await screen.findByText(
          "Select a schematic element to configure its properties",
        ),
      ).toBeDefined();
      expect(error).not.toHaveBeenCalled();
      expect(statuses.filter((s) => s.variant === "error")).toEqual([]);
    });
  });

  describe("tabs", () => {
    it("opens a symbol on its first tab", async () => {
      const { result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createValveNodeConfig,
      });
      await screen.findByRole("tab", { name: "Style" });
      const rail = result.container.querySelector<HTMLElement>(
        ".pluto-properties-tabs",
      );
      assertDefined(rail);
      const tab = within(rail).getByRole("tab", { name: "Telemetry" });
      expect(tab.ariaSelected).toBe("true");
    });

    it("keeps the selected tab when another symbol is selected", async () => {
      const { key, store } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        sessionState: { selected: ["n1"] },
        createConfig: createValveNodeConfig,
      });
      fireEvent.click(await screen.findByRole("tab", { name: "Style" }));
      act(() => {
        store.dispatch(Session.Schematic.setSelected({ key, selected: ["n2"] }));
      });
      await waitFor(() =>
        expect(screen.getByRole("tab", { name: "Style" }).ariaSelected).toBe("true"),
      );
    });
  });

  describe("custom symbol node", () => {
    it("opens the editor on the custom symbol that the node draws", async () => {
      const symbol = await client.schematics.symbols.create(
        createSymbolPayload(uniqueName("custom")),
      );
      const { result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: () =>
          PSchematic.Node.createConfig({
            variant: "symbol",
            spec: { type: "custom", key: symbol.key },
          }),
      });
      fireEvent.click(await within(result.baseElement).findByLabelText("Edit symbol"));
      expect(await screen.findByDisplayValue(symbol.name)).toBeDefined();
    });

    it("offers no edit for a built-in symbol", async () => {
      await renderProperties({ nodeKeys: ["n1"], createConfig: createValveNodeConfig });
      await screen.findByRole("tab", { name: "Style" });
      expect(screen.queryByLabelText("Edit symbol")).toBeNull();
    });
  });

  describe("grouped selection", () => {
    const nodeKeys = ["g1", "n1", "n2", "n3"];
    const parents = { n1: "g1", n2: "g1" };
    const createGroupedConfig = (key: string): Record<string, unknown> =>
      key === "g1"
        ? PSchematic.Node.createConfig({
            variant: "group_box",
          })
        : createValveConfig();

    it("routes a grouped member plus a loose symbol to the multi form", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        parents,
        sessionState: { selected: ["n1", "n3"] },
      });
      await screen.findByText("Arrange");
    });

    it("rotates the members of a group selected without the group", async () => {
      const { key, result } = await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        parents,
        sessionState: { selected: ["n1", "n2"] },
      });
      await screen.findByText("Rotate");
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      const turned = location.rotate("left", "clockwise");
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).orientation)
        .toEqual(turned);
      expect((await retrieveConfig(key, "n2")).orientation).toEqual(turned);
    });

    it("skips a locked group's members when rotating", async () => {
      const { key, result } = await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        locked: ["g1"],
        parents,
        sessionState: { selected: nodeKeys },
      });
      await screen.findByText("Align");
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      await expect
        .poll(async () => (await retrieveConfig(key, "n3")).orientation)
        .toEqual(location.rotate("left", "clockwise"));
      expect((await retrieveConfig(key, "n1")).orientation).toBe("left");
    });

    it("skips a locked group's members when applying label props", async () => {
      const { key, result } = await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        locked: ["g1"],
        parents,
        sessionState: { selected: nodeKeys },
      });
      await screen.findByText("Align");
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "200" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n3")).label)
        .toMatchObject({ maxInlineSize: 200 });
      expect((await retrieveConfig(key, "n1")).label).not.toMatchObject({
        maxInlineSize: 200,
      });
    });

    it("asks to unlock a locked group selected with its members", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        locked: ["g1"],
        parents,
        sessionState: { selected: ["g1", "n1", "n2"] },
      });
      await screen.findByText("Unlock the group to edit its members.");
      expect(screen.queryByText("Arrange")).toBeNull();
    });

    it("hides the label section when every labeled symbol is locked", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: (key) =>
          key === "n3" ? createLineNodeConfig() : createGroupedConfig(key),
        locked: ["g1"],
        parents,
        sessionState: { selected: nodeKeys },
      });
      await screen.findByText("Colors");
      expect(screen.queryByText("Wrap width")).toBeNull();
    });

    it("skips a locked group's members when setting a role color", async () => {
      const { key } = await renderProperties({
        nodeKeys,
        createConfig: (key) =>
          key === "g1" ? createGroupedConfig(key) : createValveNodeConfig(),
        locked: ["g1"],
        parents,
        sessionState: { selected: nodeKeys },
      });
      await screen.findByText("Colors");
      setRoleColor("Color", RED);
      await expect
        .poll(async () => fixedHexOf((await retrieveConfig(key, "n3")).color))
        .toBe(RED);
      expect((await retrieveConfig(key, "n1")).color).toBeUndefined();
    });

    it("routes a group selected with its members to the multi form", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        parents,
        sessionState: { selected: ["g1", "n1", "n2"] },
      });
      await screen.findByText("Arrange");
      expect(screen.queryByText("Groups have no editable properties.")).toBeNull();
    });
  });

  describe("multi-element colors", () => {
    it("sets a stroke on every selected symbol whose stroke is auto", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBoxConfig,
      });
      await screen.findByText("Colors");
      expect(getHexInput("Stroke").placeholder).toBe("Auto");
      setRoleColor("Stroke", RED);
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => fixedHexOf(c.strokeColor)),
        )
        .toEqual([RED, RED]);
    });

    it("sends only the field that the edit changes", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"], createConfig: createBoxConfig });
      await screen.findByText("Colors");
      const send = spyOnSend(client);
      setRoleColor("Stroke", RED);
      await waitFor(() =>
        expect(
          send.mock.calls.find(([target]) => target === "/schematic/dispatch")?.[1],
        ).toMatchObject({
          actions: ["n1", "n2"].map((key) => ({
            type: "set",
            set: { path: ["nodes", key, "config", "stroke_color"] },
          })),
        }),
      );
    });

    it("shows Mixed when the selected strokes differ", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          key === "n1"
            ? { ...createBoxConfig(), strokeColor: fixed(RED) }
            : createBoxConfig(),
      });
      await screen.findByText("Colors");
      expect(getHexInput("Stroke").placeholder).toBe("Mixed");
      expect(getHexInput("Stroke").value).toBe("");
    });

    it("shows the shared stroke when every selected symbol has it", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => ({ ...createBoxConfig(), strokeColor: fixed(RED) }),
      });
      await screen.findByText("Colors");
      expect(getHexInput("Stroke").value).toBe("ff0000");
    });

    it("clears the stroke on every selected symbol with Auto", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => ({
          ...createBoxConfig(),
          strokeColor: fixed(key === "n1" ? RED : GREEN),
        }),
      });
      await screen.findByText("Colors");
      clearRoleColor("Stroke");
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => c.strokeColor),
        )
        .toEqual([undefined, undefined]);
    });

    it("shows the fill that auto-filled symbols paint", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => PSchematic.Node.createConfig({ variant: "button" }),
      });
      await screen.findByText("Colors");
      expect(getHexInput("Fill").placeholder).toBe("Auto");
      const swatch = getHexInput("Fill")
        .closest(".lyra-color-input")
        ?.querySelector<HTMLElement>(".lyra-color-swatch");
      assertDefined(swatch);
      expect(swatch.style.getPropertyValue("--pluto-swatch-color")).not.toBe(
        "#00000000",
      );
    });

    it("shows the first series color as the stroke of auto-stroked gauges", async () => {
      const [first] = (
        await client.colors.retrieve({ groups: [clientColor.SERIES_PALETTE] })
      ).sort(clientColor.compare);
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => PSchematic.Node.createConfig({ variant: "gauge" }),
      });
      await screen.findByText("Colors");
      const swatch = getSwatches("Stroke")[0];
      await waitFor(() =>
        expect(swatch.style.getPropertyValue("--pluto-swatch-color")).toBe(
          color.hex(first.light),
        ),
      );
    });

    it("shows Mixed when auto-filled symbols paint different fills", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          key === "n1"
            ? PSchematic.Node.createConfig({ variant: "button" })
            : createBoxConfig(),
      });
      await screen.findByText("Colors");
      expect(getHexInput("Fill").placeholder).toBe("Mixed");
    });

    it("writes a fill only to the symbols that have one", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => (key === "n1" ? createBoxConfig() : createValveConfig()),
      });
      await screen.findByText("Colors");
      setRoleColor("Fill", BLUE);
      await expect
        .poll(async () => fixedHexOf((await retrieveConfig(key, "n1")).fillColor))
        .toBe(BLUE);
      expect((await retrieveConfig(key, "n2")).fillColor).toBeUndefined();
    });

    it("stores a named fill picked from a palette", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: uniqueName("palette"),
      });
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: GREEN,
        group: palette.key,
      });
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBoxConfig,
      });
      await screen.findByText("Colors");
      fireEvent.click(getSwatches("Fill")[0]);
      fireEvent.click(await screen.findByRole("button", { name: named.name }));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2"].map(async (k) => (await retrieveConfig(key, k)).fillColor),
            ),
        )
        .toEqual([
          { type: "named", key: named.key },
          { type: "named", key: named.key },
        ]);
    });

    it("hides the roles that no selected symbol has", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Colors");
      expect(screen.queryByLabelText("Fill")).toBeNull();
      expect(screen.queryByLabelText("Text")).toBeNull();
    });

    it("lists only stored colors in Selection", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Colors");
      expect(screen.queryByText("Selection")).toBeNull();
    });

    it("recolors the node color of symbol nodes", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => ({ ...createValveNodeConfig(), color: fixed(RED) }),
      });
      await screen.findByText("Selection");
      fireEvent.click(getSwatches("Selection")[0]);
      fireEvent.change(screen.getByLabelText("Hex"), {
        target: { value: BLUE.slice(1) },
      });
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => fixedHexOf(c.color)),
        )
        .toEqual([BLUE, BLUE]);
    });

    it("sets the color of every selected symbol node", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createValveNodeConfig,
      });
      await screen.findByText("Colors");
      expect(getHexInput("Color").placeholder).toBe("Auto");
      setRoleColor("Color", RED);
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => fixedHexOf(c.color)),
        )
        .toEqual([RED, RED]);
    });

    it("recolors every field that holds a selection color", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        createConfig: (key) => {
          if (key === "n1") return { ...createBoxConfig(), strokeColor: fixed(RED) };
          if (key === "n2") return { ...createValveNodeConfig(), color: fixed(RED) };
          return { ...createBoxConfig(), fillColor: fixed(GREEN) };
        },
      });
      await screen.findByText("Selection");
      const [red] = getSwatches("Selection");
      expect(getSwatches("Selection")).toHaveLength(2);
      fireEvent.click(red);
      fireEvent.change(screen.getByLabelText("Hex"), {
        target: { value: BLUE.slice(1) },
      });
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await expect
        .poll(async () => {
          const [n1, n2, n3] = await Promise.all(
            ["n1", "n2", "n3"].map(async (k) => await retrieveConfig(key, k)),
          );
          return [
            fixedHexOf(n1.strokeColor),
            fixedHexOf(n2.color),
            fixedHexOf(n3.fillColor),
          ];
        })
        .toEqual([BLUE, BLUE, GREEN]);
    });

    it("recolors live while the picker is open without merging groups", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          key === "n1"
            ? { ...createBoxConfig(), strokeColor: fixed(RED) }
            : { ...createBoxConfig(), strokeColor: fixed(GREEN) },
      });
      await screen.findByText("Selection");
      const [red] = getSwatches("Selection");
      const strokes = async (): Promise<Array<string | undefined>> =>
        await Promise.all(
          ["n1", "n2"].map(async (k) =>
            fixedHexOf((await retrieveConfig(key, k)).strokeColor),
          ),
        );
      fireEvent.click(red);
      const hex = screen.getByLabelText("Hex");
      fireEvent.change(hex, { target: { value: GREEN.slice(1) } });
      await expect.poll(strokes).toEqual([GREEN, GREEN]);
      fireEvent.change(hex, { target: { value: BLUE.slice(1) } });
      await expect.poll(strokes).toEqual([BLUE, GREEN]);
    });

    it("sets a staleness timeout only on the symbols that have staleness", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => (key === "n1" ? createValveConfig() : createBoxConfig()),
      });
      await screen.findByText("Staleness");
      const input = getInputByItemLabel(result.container, "Timeout");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "7s" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).stalenessTimeout)
        .toBe(TimeSpan.seconds(7).nanoseconds);
      expect((await retrieveConfig(key, "n2")).stalenessTimeout).toBeUndefined();
    });

    it("hides the staleness group when no selected symbol has staleness", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"], createConfig: createBoxConfig });
      await screen.findByText("Colors");
      expect(screen.queryByText("Staleness")).toBeNull();
    });

    it("applies a symbol scale to every selected symbol", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Symbol size");
      const input = getInputByItemLabel(result.container, "Scale");
      fireEvent.change(input, { target: { value: "150" } });
      fireEvent.blur(input);
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => c.scale),
        )
        .toEqual([1.5, 1.5]);
    });

    it("hides the symbol size group when no selected symbol has a scale", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"], createConfig: createBoxConfig });
      await screen.findByText("Colors");
      expect(screen.queryByText("Symbol size")).toBeNull();
    });
  });

  describe("edges", () => {
    const renderWithEdge = async () => {
      const Harness = (): ReactElement => <TabToolbar />;
      return await renderSchematic(Harness, {
        schematic: {
          nodes: ["n1", "n2"].map((key) => ({
            key,
            position: { x: 0, y: 0 },
            config: schematic.nodeConfigZ.parse(createBoxConfig()),
          })),
          edges: [
            {
              key: "e1",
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
            changing: false,
          },
        },
      });
    };

    it("writes a stroke width edit to the edge config", async () => {
      const { key } = await renderWithEdge();
      const width = await screen.findByLabelText("Width");
      const send = spyOnSend(client);
      fireEvent.change(width, { target: { value: "6" } });
      fireEvent.blur(width);
      await waitFor(() =>
        expect(
          send.mock.calls.find(([target]) => target === "/schematic/dispatch")?.[1],
        ).toMatchObject({
          actions: [
            {
              type: "set",
              set: { path: ["edges", "e1", "config", "stroke_width"], value: 6 },
            },
          ],
        }),
      );
      await expect
        .poll(async () => (await retrieveConfig(key, "e1")).strokeWidth)
        .toBe(6);
    });
  });

  describe("multiple lines", () => {
    interface RenderLinesParams {
      selected: string[];
      e1?: Partial<schematic.PipeEdgeConfig>;
      createConfig?: (key: string) => Record<string, unknown>;
    }

    const renderLines = async ({
      selected,
      e1 = {},
      createConfig = createValveConfig,
    }: RenderLinesParams) =>
      await renderSchematic(TabToolbar, {
        schematic: {
          nodes: ["n1", "n2", "n3"].map((key) => ({
            key,
            position: { x: 0, y: 0 },
            config: schematic.nodeConfigZ.parse(createConfig(key)),
          })),
          edges: [
            {
              key: "e1",
              source: { node: "n1", param: "out" },
              target: { node: "n2", param: "in" },
              config: schematic.edgeConfigZ.parse({ variant: "pipe", ...e1 }),
            },
            {
              key: "e2",
              source: { node: "n2", param: "out" },
              target: { node: "n3", param: "in" },
              config: schematic.edgeConfigZ.parse({ variant: "pipe" }),
            },
          ],
        },
        sessionState: {
          editable: true,
          selected,
          toolbar: {
            selectedTab: "properties",
            selectedSymbolGroup: "general",
            changing: false,
          },
        },
      });

    const linesOf = async (key: string, field: string): Promise<unknown[]> => {
      const [e1, e2] = await Promise.all([
        retrieveConfig(key, "e1"),
        retrieveConfig(key, "e2"),
      ]);
      return [e1[field], e2[field]];
    };

    it("shows no Arrange section for a line and a symbol that cannot turn", async () => {
      await renderLines({
        selected: ["n1", "e1"],
        createConfig: (key) =>
          key === "n1" ? createLineNodeConfig() : createValveConfig(),
      });
      await screen.findByText("Line label");
      expect(screen.queryByText("Arrange")).toBeNull();
    });

    it("shows the line sections and no arrange controls for lines alone", async () => {
      await renderLines({ selected: ["e1", "e2"] });
      await screen.findByText("Line label");
      expect(screen.getByText("Line style")).toBeTruthy();
      expect(screen.getByText("Route")).toBeTruthy();
      expect(screen.queryByText("Arrange")).toBeNull();
    });

    it("sets the type of every selected line and keeps its other fields", async () => {
      const label = { text: "N2", level: "small" as const, positions: [] };
      const segments = [{ direction: "x" as const, length: 20 }];
      const { key } = await renderLines({
        selected: ["e1", "e2"],
        e1: { label, segments },
      });
      await screen.findByText("Line label");
      fireEvent.click(screen.getByText("Pipe"));
      fireEvent.click(await screen.findByText("Hose"));
      await expect
        .poll(async () => await linesOf(key, "variant"))
        .toEqual(["hose", "hose"]);
      expect(await retrieveConfig(key, "e1")).toMatchObject({ label, segments });
    });

    it("sets the width of every selected line", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "e2"] });
      await screen.findByText("Line label");
      const width = getInputByItemLabel(result.container, "Width");
      fireEvent.change(width, { target: { value: "4" } });
      fireEvent.blur(width);
      await expect.poll(async () => await linesOf(key, "strokeWidth")).toEqual([4, 4]);
    });

    it("writes the label text to every selected line", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "e2"] });
      await screen.findByText("Line label");
      fireEvent.change(getInputByItemLabel(result.container, "Text"), {
        target: { value: "N2" },
      });
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toEqual([
          { text: "N2", level: "small", positions: [] },
          { text: "N2", level: "small", positions: [] },
        ]);
    });

    it("shows Mixed for different label texts and writes a new one to all", async () => {
      const { key, result } = await renderLines({
        selected: ["e1", "e2"],
        e1: { label: { text: "O2", level: "small", positions: [] } },
      });
      await screen.findByText("Line label");
      const input = getInputByItemLabel(result.container, "Text");
      expect(input.value).toBe("");
      expect(input.placeholder).toBe("Mixed");
      fireEvent.change(input, { target: { value: "N2" } });
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toEqual([
          { text: "N2", level: "small", positions: [] },
          { text: "N2", level: "small", positions: [] },
        ]);
    });

    it("sets the label size of every selected line", async () => {
      const { key } = await renderLines({ selected: ["e1", "e2"] });
      await screen.findByText("Line label");
      fireEvent.click(screen.getByText("XL"));
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toMatchObject([{ level: "h2" }, { level: "h2" }]);
    });

    it("resets the path of only the lines that have one", async () => {
      const segments = [{ direction: "x" as const, length: 20 }];
      const { key } = await renderLines({ selected: ["e1", "e2"], e1: { segments } });
      expect(await screen.findByText("Mixed")).toBeTruthy();
      const send = spyOnSend(client);
      fireEvent.click(screen.getByText("Reset"));
      await expect.poll(async () => await linesOf(key, "segments")).toEqual([[], []]);
      const paths = send.mock.calls
        .filter(([target]) => target === "/schematic/dispatch")
        .flatMap(
          ([, req]) =>
            (req as { actions: Array<{ set?: { path: string[] } }> }).actions,
        )
        .map((a) => a.set?.path[1]);
      expect(paths).not.toContain("e2");
    });

    it("keeps line labels out of the symbol label section", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "n1", "n2"] });
      await screen.findByText("Line label");
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "200" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).label)
        .toMatchObject({ maxInlineSize: 200 });
      expect((await retrieveConfig(key, "e1")).label).toEqual({
        text: "",
        level: "small",
        positions: [],
      });
    });

    it("shows only the rotate controls for one symbol among lines", async () => {
      await renderLines({ selected: ["n1", "e1", "e2"] });
      await screen.findByText("Arrange");
      expect(screen.getByText("Rotate")).toBeTruthy();
      expect(screen.queryByText("Align")).toBeNull();
      expect(screen.queryByText("Rotate selection")).toBeNull();
    });
  });

  describe("multiple selection", () => {
    it("hides the spacing controls for fewer than three selections", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Align");
      expect(screen.queryByText("Spacing")).toBeNull();
    });

    it("rotates every selected symbol's orientation", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Align");
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      await pollBothOrientations(key, location.rotate("left", "clockwise"));
    });

    it("applies label wrap width to every selected symbol", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Align");
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "200" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).label)
        .toMatchObject({ maxInlineSize: 200 });
    });

    it("shows the default wrap width until a symbol has one", async () => {
      const { result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => PSchematic.Node.createConfig({ variant: "button" }),
      });
      await screen.findByText("Align");
      expect(getInputByItemLabel(result.container, "Wrap width").value).toBe("150");
    });

    it("keeps the wrap width of every selected symbol when cleared", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () =>
          PSchematic.Node.createConfig({
            variant: "tank",
            label: { maxInlineSize: 80 },
          }),
      });
      await screen.findByText("Align");
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.blur(input);
      await expect.poll(() => input.value).toBe("80");
      expect((await retrieveConfig(key, "n1")).label).toMatchObject({
        maxInlineSize: 80,
      });
      expect((await retrieveConfig(key, "n2")).label).toMatchObject({
        maxInlineSize: 80,
      });
    });

    it("rotates the whole selection, still rotating orientations when layout fails", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Align");
      fireEvent.click(getIconButton(result.container, "rotate-around-center-ccw"));
      await pollBothOrientations(key, location.rotate("left", "counterclockwise"));
    });

    it("reports a layout error for every alignment action in an unmeasurable DOM", async () => {
      const statuses: Status.NotificationSpec[] = [];
      const onStatuses = (next: Status.NotificationSpec[]) => {
        statuses.length = 0;
        statuses.push(...next);
      };
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        onStatuses,
      });
      await screen.findByText("Align");
      for (const icon of [
        "align-y-center",
        "align-x-center",
        "align-left",
        "align-top",
        "align-bottom",
        "align-right",
      ])
        fireEvent.click(getIconButton(result.container, icon));
      await waitFor(() =>
        expect(
          statuses.some(
            (st) => st.variant === "error" && st.message === "Failed to align symbols",
          ),
        ).toBe(true),
      );
      expect((await retrieveConfig(key, "n1")).orientation).toBe("left");
    });

    it("surfaces a layout error when node elements are not measurable", async () => {
      const statuses: Status.NotificationSpec[] = [];
      const onStatuses = vi.fn((next: Status.NotificationSpec[]) => {
        statuses.length = 0;
        statuses.push(...next);
      });
      const { result } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        onStatuses,
      });
      await screen.findByText("Spacing");
      fireEvent.click(getIconButton(result.container, "distribute-x"));
      await waitFor(() =>
        expect(
          statuses.some(
            (st) =>
              st.variant === "error" && st.message === "Failed to distribute symbols",
          ),
        ).toBe(true),
      );
    });
  });
});
