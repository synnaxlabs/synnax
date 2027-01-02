// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  color as clientColor,
  schematic,
  type text,
} from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { theme } from "@synnaxlabs/lyra/theme";
import { Schematic } from "@synnaxlabs/pluto";
import {
  box,
  color,
  DataType,
  location,
  sleep,
  TimeSpan,
  uuid,
  xy,
} from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import {
  client,
  createSymbolPayload,
  preloadTab,
  renderSchematic,
  retrieveNames,
  TabToolbar,
} from "@/feature/schematic/testutil";
import { getSwitch } from "@/platform/modals/testutil";
import {
  getHexInput,
  getSwatches,
  openTextStyle,
  pickTextStyle,
} from "@/platform/multiedit/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  dragHandle,
  getIconButton,
  getInputByItemLabel,
  pickOption,
} from "@/testutil";

const createValveConfig = (): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
  });

interface RenderPropertiesParams {
  nodeKeys: string[];
  sessionState?: Partial<Session.Schematic.State>;
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
  createConfig?: (key: string) => Record<string, unknown>;
  /** The names of the nodes, by node key. */
  names?: Record<string, string>;
  /** The group of each grouped node, by node key. */
  parents?: Record<string, string>;
  /** The keys of the locked nodes. */
  locked?: string[];
  edges?: schematic.New["edges"];
}

const renderProperties = async ({
  nodeKeys,
  sessionState,
  onStatuses = () => {},
  createConfig = createValveConfig,
  names = {},
  parents = {},
  locked = [],
  edges = [],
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
        name: names[key],
        position: { x: 0, y: 0 },
        config: schematic.nodeConfigZ.parse(createConfig(key)),
        parent: parents[key],
        locked: locked.includes(key),
      })),
      edges,
    },
    sessionState: {
      editable: true,
      selected: nodeKeys,
      toolbar: {
        selectedTab: "properties",
        selectedSymbolGroup: "general",
        symbolSet: "full",
        changing: false,
      },
      ...sessionState,
    },
  });
};

const createBoxConfig = (): Record<string, unknown> =>
  Schematic.Node.createConfig({ variant: "box" });

const createLineNodeConfig = (): Record<string, unknown> =>
  Schematic.Node.createConfig({ variant: "line" });

const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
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

/** @returns the color that the first swatch of a control shows. */
const shownColor = (label: string): string => {
  const [swatch] = getSwatches(label);
  assertDefined(swatch);
  return swatch.style.getPropertyValue("--pluto-swatch-color");
};

const createTankConfig = (): Record<string, unknown> => ({
  ...Schematic.Node.createConfig({ variant: "tank" }),
  strokeColor: fixed(RED),
});

const createCoilConfig = (): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "immersion_coil" },
  });

const retrieveConfig = async (
  key: string,
  nodeKey: string,
): Promise<Record<string, unknown>> => {
  const retrieved = await client.schematics.retrieve(key);
  return client.schematics.configsOf(retrieved)[nodeKey];
};

// readoutHiddenOf returns the stored choice of a symbol to hide its readout.
const readoutHiddenOf = async (
  key: string,
  nodeKey: string,
): Promise<boolean | undefined> => {
  const config = await retrieveConfig(key, nodeKey);
  return (config.readout as schematic.ReadoutConfig | undefined)?.hidden;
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

// Opens a tab of the properties. A tab draws only its own fields. The toolbar has its
// own Control tab, so the search stays in the Properties tabs.
const findRail = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const el = document.querySelector<HTMLElement>(".pluto-properties-tabs");
    assertDefined(el);
    return el;
  });

const openTab = async (name: string): Promise<void> => {
  fireEvent.click(await within(await findRail()).findByRole("tab", { name }));
};

const readTabs = async (): Promise<(string | null)[]> =>
  within(await findRail())
    .getAllByRole("tab")
    .map((tab) => tab.textContent);

const SMALL: text.Ref = { type: "fixed", size: 12, weight: 400 };
const LARGE: text.Ref = { type: "fixed", size: 20, weight: 700 };

const createTextStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
  await client.textStyles.create({
    name: uniqueName("style"),
    size: 24,
    weight: 600,
    ...style,
  });

await preloadTab();

describe("Schematic toolbar Properties", () => {
  describe("single selection", () => {
    it("takes back a weight and the color it keeps in one undo step", async () => {
      const style = await createTextStyle({ color: fixed(GREEN) });
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: () =>
          Schematic.Node.createConfig({
            variant: "readout",
            textStyle: { type: "named", key: style.key },
          }),
      });
      const before = await retrieveConfig(key, "n1");
      await openTab("Style");
      const dialog = await openTextStyle(style.name);
      fireEvent.click(within(dialog).getByText("Custom"));
      fireEvent.click(within(dialog).getByText("Normal"));
      await expect
        .poll(async () => await retrieveConfig(key, "n1"))
        .toMatchObject({
          textStyle: { type: "fixed", size: 24, weight: 400 },
          textColor: fixed(GREEN),
        });
      await act(async () => {
        await client.schematics.undo(key);
      });
      await expect.poll(async () => await retrieveConfig(key, "n1")).toEqual(before);
    });

    it("writes a name edit to the schematic, the breadcrumb, and the Text hint", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
      });
      await openTab("Label");
      fireEvent.change(getInputByItemLabel(result.container, "Name"), {
        target: { value: "Main valve" },
      });
      await waitFor(async () =>
        expect(await retrieveNames(key)).toEqual({ n1: "Main valve" }),
      );
      expect(await screen.findByText("Main valve")).toBeDefined();
      const text = getInputByItemLabel(result.container, "Text");
      expect([text.value, text.placeholder]).toEqual(["", "Main valve"]);
    });

    it("gives the label its own text and keeps the name", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        names: { n1: "Vent valve" },
      });
      await openTab("Label");
      fireEvent.change(getInputByItemLabel(result.container, "Text"), {
        target: { value: "VV-2" },
      });
      await waitFor(async () =>
        expect((await retrieveConfig(key, "n1")).label).toMatchObject({ text: "VV-2" }),
      );
      expect(await retrieveNames(key)).toEqual({ n1: "Vent valve" });
      expect(screen.getByText("Vent valve")).toBeDefined();
    });

    it("hides the label and keeps the name", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        names: { n1: "Vent valve" },
      });
      await openTab("Label");
      expect(getSwitch("Show").checked).toBe(true);
      fireEvent.click(getSwitch("Show"));
      await waitFor(async () =>
        expect((await retrieveConfig(key, "n1")).label).toMatchObject({ hidden: true }),
      );
      expect(await retrieveNames(key)).toEqual({ n1: "Vent valve" });
    });

    it("writes the name of a selected line", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        edges: [
          {
            key: "e1",
            source: { node: "n1", param: "1" },
            target: { node: "n2", param: "2" },
            config: schematic.edgeConfigZ.parse({ variant: "pipe" }),
          },
        ],
        sessionState: { selected: ["e1"] },
      });
      await openTab("Label");
      fireEvent.change(getInputByItemLabel(result.container, "Name"), {
        target: { value: "Pressurant" },
      });
      await waitFor(async () =>
        expect(await retrieveNames(key)).toMatchObject({ e1: "Pressurant" }),
      );
    });

    it.each(["line", "text_box"] as const)(
      "writes the name of a selected %s, which has no label",
      async (variant) => {
        const { key, result } = await renderProperties({
          nodeKeys: ["n1"],
          createConfig: () => Schematic.Node.createConfig({ variant }),
        });
        await waitFor(() => getInputByItemLabel(result.container, "Name"));
        fireEvent.change(getInputByItemLabel(result.container, "Name"), {
          target: { value: "Heading" },
        });
        await waitFor(async () =>
          expect(await retrieveNames(key)).toEqual({ n1: "Heading" }),
        );
      },
    );

    it("shows an edit that another client makes to the selected element", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
      });
      await openTab("Label");
      const remote = createTestClient();
      await remote.schematics.retrieve(key);
      await act(async () => {
        await remote.schematics.dispatch(
          key,
          schematic.set({
            path: ["nodes", "n1", "config", "label", "text"],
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
        createConfig: createValveConfig,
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

  it("shows the form of the one element left when another client removes the other", async () => {
    const { key } = await renderProperties({
      nodeKeys: ["n1", "n2"],
      names: { n1: "Vent", n2: "Fill" },
    });
    await screen.findByRole("tab", { name: "Style" });
    expect(screen.queryByText("Vent")).toBeNull();
    await waitForStreamLive(client.connection);
    const remote = createTestClient();
    await remote.schematics.retrieve(key);
    await act(async () => {
      await remote.schematics.dispatch(key, schematic.removeNode({ key: "n2" }));
    });
    // The breadcrumb names one selected element, never several.
    expect(await screen.findByText("Vent")).toBeDefined();
  });

  describe("tabs", () => {
    it("opens a symbol on its first tab", async () => {
      const { result } = await renderProperties({
        nodeKeys: ["n1"],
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
        createConfig: createValveConfig,
      });
      fireEvent.click(await screen.findByRole("tab", { name: "Style" }));
      act(() => {
        store.dispatch(Session.Schematic.setSelected({ key, selected: ["n2"] }));
      });
      await waitFor(() =>
        expect(screen.getByRole("tab", { name: "Style" }).ariaSelected).toBe("true"),
      );
    });

    it("shows the first tab while the selection has no field for the stored tab", async () => {
      const { key, store } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        sessionState: { selected: ["n1", "n2"] },
        createConfig: (key) => (key === "n1" ? createValveConfig() : createBoxConfig()),
      });
      const select = (selected: string[]): void =>
        act(() => {
          store.dispatch(Session.Schematic.setSelected({ key, selected }));
        });
      const selectedTab = (name: string): string | null =>
        screen.getByRole("tab", { name }).ariaSelected;
      await openTab("Telemetry");
      select(["n2", "n3"]);
      await waitFor(() => expect(selectedTab("Arrange")).toBe("true"));
      select(["n1", "n2"]);
      await waitFor(() => expect(selectedTab("Telemetry")).toBe("true"));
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
          Schematic.Node.createConfig({
            variant: "symbol",
            spec: { type: "custom", key: symbol.key },
          }),
      });
      fireEvent.click(await within(result.baseElement).findByLabelText("Edit symbol"));
      expect(await screen.findByDisplayValue(symbol.name)).toBeDefined();
    });

    it("offers no edit for a built-in symbol", async () => {
      await renderProperties({ nodeKeys: ["n1"], createConfig: createValveConfig });
      await screen.findByRole("tab", { name: "Style" });
      expect(screen.queryByLabelText("Edit symbol")).toBeNull();
    });
  });

  describe("places", () => {
    let state: schematic.StateBinding;
    let command: channel.Key;
    beforeAll(async () => {
      const create = async (name: string): Promise<channel.Key> => {
        const { key } = await client.channels.create({
          name: uniqueName(name),
          dataType: DataType.UINT8,
          virtual: true,
        });
        return key;
      };
      command = await create("valve_command");
      const key = await create("valve_state");
      state = schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "channel", key },
      });
    });

    const createLiveValve = (): Record<string, unknown> => ({
      ...createValveConfig(),
      states: [state],
    });

    const openPlaces = async (
      params: Partial<RenderPropertiesParams> = {},
    ): Promise<string> => {
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createLiveValve,
        names: { n1: "Vent", n2: "Purge", n3: "Fill" },
        ...params,
      });
      await openTab("Label");
      await screen.findByRole("button", { name: "Readout" });
      return key;
    };

    // Drags an item in the picture, from its middle to the middle of another one.
    const pressItem = (name: string) => {
      const el = screen.getByRole("button", { name });
      const from = box.center(box.construct(el));
      const at = (by: xy.XY) => ({
        pointerId: 1,
        isPrimary: true,
        button: 0,
        clientX: from.x + by.x,
        clientY: from.y + by.y,
      });
      el.setPointerCapture = vi.fn();
      fireEvent.pointerDown(el, at(xy.ZERO));
      return {
        move: (by: xy.XY) => fireEvent.pointerMove(el, at(by)),
        drop: (by: xy.XY) => fireEvent.pointerUp(el, at(by)),
      };
    };

    const dragToReadout = async (): Promise<void> => {
      const centerOf = (name: string): xy.XY =>
        box.center(box.construct(screen.getByRole("button", { name })));
      const from = centerOf("Name");
      const to = centerOf("Readout");
      const by = { x: to.x - from.x, y: to.y - from.y };
      const drag = pressItem("Name");
      drag.move(by);
      await waitFor(() =>
        expect(
          document.querySelector(".console-schematic-places__hints rect"),
        ).not.toBeNull(),
      );
      drag.drop(by);
    };

    const placesOf = async (key: string, node: string): Promise<schematic.Places> =>
      schematic.symbolNodeConfigZ.parse(await retrieveConfig(key, node)).places;
    const sidesOf = async (key: string, node: string): Promise<string[]> =>
      (await placesOf(key, node)).items.map(({ item, side }) => `${item} ${side}`);

    it("moves an item to the side that a drag drops it on", async () => {
      const key = await openPlaces();
      await dragToReadout();
      await expect
        .poll(async () => (await sidesOf(key, "n1")).toSorted())
        .toEqual(["label bottom", "readout bottom"]);
    });

    const createCommandValve = (): Record<string, unknown> => ({
      ...createValveConfig(),
      states: [{ ...state, source: { ...state.source, command } }],
      control: { hidden: false },
    });

    describe("the items that the symbol draws", () => {
      const shown = (): string[] =>
        ["Name", "Readout", "Control"].filter(
          (name) => screen.queryByRole("button", { name }) != null,
        );

      it("shows the control of a symbol that commands a channel", async () => {
        await openPlaces({ createConfig: createCommandValve });
        await expect.poll(shown).toEqual(["Name", "Readout", "Control"]);
      });

      it("leaves out the name of a symbol that has none", async () => {
        await openPlaces({ createConfig: createCommandValve, names: {} });
        await expect.poll(shown).toEqual(["Readout", "Control"]);
      });

      it("leaves out the control of a disabled symbol", async () => {
        await openPlaces({
          createConfig: () => ({ ...createCommandValve(), disabled: true }),
        });
        await expect.poll(shown).toEqual(["Name", "Readout"]);
      });

      it("leaves out the control once a channel of the symbol is deleted", async () => {
        const { key: gone } = await client.channels.create({
          name: uniqueName("valve_gone"),
          dataType: DataType.UINT8,
          virtual: true,
        });
        const { source } = state;
        await openPlaces({
          createConfig: () => ({
            ...createCommandValve(),
            states: [{ ...state, source: { ...source, command: gone } }],
          }),
        });
        await expect.poll(shown).toEqual(["Name", "Readout", "Control"]);
        await client.channels.delete(gone);
        await expect.poll(shown).toEqual(["Name", "Readout"]);
      });
    });

    describe("a tank with its own scale", () => {
      const createScaledTank =
        (scaleSide: "left" | "right", places?: unknown) =>
        (): Record<string, unknown> => ({
          ...createTankConfig(),
          channel: command,
          readoutVisible: true,
          scaleVisible: true,
          scaleSide,
          ...(places == null ? {} : { places: schematic.placesZ.parse(places) }),
        });
      const scaleBox = (): box.Box => {
        const el = document.querySelector(".console-schematic-places__scale");
        if (el == null) throw new Error("the picture shows no scale");
        return box.construct(el);
      };
      const bodyBox = (): box.Box => {
        const el = document.querySelector(".console-schematic-places__body");
        if (el == null) throw new Error("the picture shows no body");
        return box.construct(el);
      };

      it.each(["left", "right"] as const)(
        "shows the scale on the %s and puts the readout past it",
        async (side) => {
          const items = [{ item: "readout", side }];
          await openPlaces({ createConfig: createScaledTank(side, { items }) });
          const scale = scaleBox();
          const readout = box.construct(
            screen.getByRole("button", { name: "Readout" }),
          );
          if (side === "left") {
            expect(box.right(scale)).toBeLessThan(box.left(bodyBox()));
            expect(box.right(readout)).toBeLessThan(box.left(scale));
          } else {
            expect(box.left(scale)).toBeGreaterThan(box.right(bodyBox()));
            expect(box.left(readout)).toBeGreaterThan(box.right(scale));
          }
        },
      );

      it("starts the readout in the center, where a drag can put the name too", async () => {
        const key = await openPlaces({ createConfig: createScaledTank("right") });
        const readout = box.construct(screen.getByRole("button", { name: "Readout" }));
        const middle = box.center(bodyBox());
        expect(xy.distance(box.center(readout), middle)).toBeLessThan(2);
        await dragToReadout();
        await expect
          .poll(async () => {
            const config = schematic.tankNodeConfigZ.parse(
              await retrieveConfig(key, "n1"),
            );
            return config.places.items.find(({ item }) => item === "label")?.side;
          })
          .toBe("center");
      });
    });

    describe("a control that nobody placed", () => {
      const boxOf = (name: string): box.Box =>
        box.construct(screen.getByRole("button", { name }));
      const openControl = async (): Promise<string> => {
        const key = await openPlaces({ createConfig: createCommandValve });
        await screen.findByRole("button", { name: "Control" });
        return key;
      };
      const isBeside = (): boolean =>
        box.left(boxOf("Control")) >= box.right(boxOf("Readout")) &&
        Math.abs(box.center(boxOf("Control")).y - box.center(boxOf("Readout")).y) < 1;

      it("stays beside the readout and is not stored when the readout moves", async () => {
        const key = await openControl();
        expect(isBeside()).toBe(true);
        const readout = box.center(boxOf("Readout"));
        const name = box.center(boxOf("Name"));
        const by = { x: name.x - readout.x, y: name.y - readout.y };
        const drag = pressItem("Readout");
        drag.move(by);
        drag.drop(by);
        await expect
          .poll(async () => (await sidesOf(key, "n1")).toSorted())
          .toEqual(["label top", "readout top"]);
        await expect.poll(isBeside).toBe(true);
      });

      it("takes the side that a drag drops it on", async () => {
        const key = await openControl();
        const control = box.center(boxOf("Control"));
        const name = box.center(boxOf("Name"));
        const by = { x: name.x - control.x, y: name.y - control.y };
        const drag = pressItem("Control");
        drag.move(by);
        drag.drop(by);
        await expect
          .poll(async () => await sidesOf(key, "n1"))
          .toContain("control top");
      });
    });

    it("moves only the dragged item of every symbol", async () => {
      const key = await openPlaces({
        nodeKeys: ["n1", "n2"],
        createConfig: (node) => ({
          ...createLiveValve(),
          places: schematic.placesZ.parse({
            items: node === "n2" ? [{ item: "readout", side: "right" }] : [],
          }),
        }),
      });
      await dragToReadout();
      await expect
        .poll(async () => (await sidesOf(key, "n1")).toSorted())
        .toEqual(["label bottom", "readout bottom"]);
      await expect
        .poll(async () => (await sidesOf(key, "n2")).toSorted())
        .toEqual(["label bottom", "readout right"]);
    });

    it("keeps how each other symbol lays out the side", async () => {
      const sides = [{ side: "bottom", direction: "y", align: "start" }];
      const key = await openPlaces({
        nodeKeys: ["n1", "n2"],
        createConfig: (node) => ({
          ...createLiveValve(),
          places: schematic.placesZ.parse(node === "n2" ? { sides } : {}),
        }),
      });
      await dragToReadout();
      await expect
        .poll(async () => (await sidesOf(key, "n2")).toSorted())
        .toEqual(["label bottom", "readout bottom"]);
      expect((await placesOf(key, "n2")).sides).toEqual(sides);
    });

    it("moves the other symbols to a place that the shown one already has", async () => {
      const items = [{ item: "label", side: "bottom" }];
      const key = await openPlaces({
        nodeKeys: ["n1", "n2"],
        createConfig: (node) => ({
          ...createLiveValve(),
          places: schematic.placesZ.parse({ items: node === "n1" ? items : [] }),
        }),
      });
      const drag = pressItem("Name");
      drag.move({ x: 0, y: 30 });
      await waitFor(() =>
        expect(
          document.querySelector(".console-schematic-places__hints"),
        ).not.toBeNull(),
      );
      drag.drop({ x: 0, y: 1 });
      await expect
        .poll(async () => (await sidesOf(key, "n2")).toSorted())
        .toEqual(["label bottom", "readout bottom"]);
      expect(await sidesOf(key, "n1")).toEqual(["label bottom"]);
    });

    it("moves no symbol on a click", async () => {
      const key = await openPlaces({
        nodeKeys: ["n1", "n2"],
        createConfig: (node) => ({
          ...createLiveValve(),
          places: schematic.placesZ.parse({
            items: node === "n1" ? [{ item: "label", side: "bottom" }] : [],
          }),
        }),
      });
      pressItem("Name").drop(xy.ZERO);
      // A later edit reaches the Core, so an earlier one would have too.
      fireEvent.click(screen.getByRole("button", { name: "Readout" }));
      fireEvent.click(getIconButton(document.body, "align-right"));
      await expect
        .poll(async () => await sidesOf(key, "n2"))
        .toEqual(["readout bottom"]);
    });

    it("puts the item back on Escape and stores nothing", async () => {
      const key = await openPlaces();
      const drag = pressItem("Name");
      drag.move({ x: 0, y: 60 });
      await waitFor(() =>
        expect(
          document.querySelector(".console-schematic-places__hints"),
        ).not.toBeNull(),
      );
      fireEvent.keyDown(window, { key: "Escape" });
      await waitFor(() =>
        expect(document.querySelector(".console-schematic-places__hints")).toBeNull(),
      );
      drag.drop({ x: 0, y: 60 });
      // A later edit reaches the Core, so an earlier one would have too.
      fireEvent.click(screen.getByRole("button", { name: "Readout" }));
      fireEvent.click(getIconButton(document.body, "align-right"));
      await expect
        .poll(async () => await sidesOf(key, "n1"))
        .toEqual(["readout bottom"]);
    });

    it("arranges and aligns the side of the picked item on every symbol", async () => {
      const key = await openPlaces({
        nodeKeys: ["n1", "n2"],
        createConfig: () => ({
          ...createLiveValve(),
          places: schematic.placesZ.parse({
            items: [{ item: "label", side: "bottom" }],
          }),
        }),
      });
      fireEvent.click(screen.getByRole("button", { name: "Readout" }));
      fireEvent.click(screen.getByText("Side by side"));
      const stored = async () =>
        await Promise.all(
          ["n1", "n2"].map(async (n) => (await placesOf(key, n)).sides),
        );
      const side = { side: "bottom", direction: "x" };
      await expect
        .poll(stored)
        .toEqual([[{ ...side, align: "center" }], [{ ...side, align: "center" }]]);
      fireEvent.click(getIconButton(document.body, "align-right"));
      await expect
        .poll(stored)
        .toEqual([[{ ...side, align: "end" }], [{ ...side, align: "end" }]]);
    });

    it("clears the places and levels the name on Reset", async () => {
      const key = await openPlaces({
        createConfig: () => ({
          ...createLiveValve(),
          label: { text: "", direction: "y" },
          places: schematic.placesZ.parse({
            items: [{ item: "label", side: "left", nudge: { x: 4, y: 4 } }],
          }),
        }),
      });
      fireEvent.click(screen.getByText("Reset"));
      await expect
        .poll(async () => await placesOf(key, "n1"))
        .toEqual({ items: [], sides: [] });
      expect((await retrieveConfig(key, "n1")).label).toMatchObject({ direction: "x" });
    });

    it("shows no places for a selection that draws no item", async () => {
      await renderProperties({
        nodeKeys: ["n1"],
        createConfig: () => ({ ...createValveConfig(), label: { hidden: true } }),
      });
      await openTab("Label");
      await screen.findByText("Wrap width");
      expect(screen.queryByText("Places")).toBeNull();
    });
  });

  describe("grouped selection", () => {
    const nodeKeys = ["g1", "n1", "n2", "n3"];
    const parents = { n1: "g1", n2: "g1" };
    const createGroupedConfig = (key: string): Record<string, unknown> =>
      key === "g1"
        ? Schematic.Node.createConfig({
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
      await screen.findByRole("tab", { name: "Arrange" });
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
      await screen.findByText("Rotate");
      // The free symbol can align to the locked group, which never moves.
      expect(screen.getByText("Align")).toBeDefined();
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      await expect
        .poll(async () => (await retrieveConfig(key, "n3")).orientation)
        .toEqual(location.rotate("left", "clockwise"));
      expect((await retrieveConfig(key, "n1")).orientation).toBe("left");
    });

    it("applies label props to the members of a locked group", async () => {
      const { key, result } = await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        locked: ["g1"],
        parents,
        sessionState: { selected: ["n1", "n2"] },
      });
      await openTab("Label");
      expect(screen.queryByRole("tab", { name: "Arrange" })).toBeNull();
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "200" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).label)
        .toMatchObject({ maxInlineSize: 200 });
      expect((await retrieveConfig(key, "n2")).label).toMatchObject({
        maxInlineSize: 200,
      });
    });

    it("offers a symbol change for the members of a locked group", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: createGroupedConfig,
        locked: ["g1"],
        parents,
        sessionState: { selected: ["n1", "n2"] },
      });
      expect(await screen.findByLabelText("Change symbol")).toBeDefined();
    });

    it("sets a role color on the members of a locked group", async () => {
      const { key } = await renderProperties({
        nodeKeys,
        createConfig: (key) =>
          key === "g1" ? createGroupedConfig(key) : createValveConfig(),
        locked: ["g1"],
        parents,
        sessionState: { selected: nodeKeys },
      });
      await openTab("Style");
      await screen.findByText("Colors");
      setRoleColor("Color", RED);
      await expect
        .poll(async () => fixedHexOf((await retrieveConfig(key, "n1")).color))
        .toBe(RED);
      expect(fixedHexOf((await retrieveConfig(key, "n3")).color)).toBe(RED);
    });

    it("routes a container selected with its members to the multi form", async () => {
      await renderProperties({
        nodeKeys,
        createConfig: (key) =>
          key === "g1"
            ? Schematic.Node.createConfig({
                variant: "group_box",
                wall: {
                  kind: "sealed",
                  outline: { type: "builtin", name: "outline_can" },
                  dimensions: { width: 300, height: 200 },
                },
              })
            : createValveConfig(),
        parents,
        sessionState: { selected: ["g1", "n1", "n2"] },
      });
      expect(await readTabs()).toContain("Control");
      expect(screen.queryByText("Group layout")).toBeNull();
    });
  });

  describe("group", () => {
    const parents = { n1: "g", n2: "g", n3: "g", n4: "g", n5: "g" };
    const nodeKeys = ["g", ...Object.keys(parents)];

    const renderGroup = async (
      fields: Partial<Omit<schematic.GroupBoxNodeConfig, "variant">> = {},
      locked: string[] = [],
    ) =>
      await renderProperties({
        nodeKeys,
        locked,
        parents,
        names: { g: "Supplies" },
        createConfig: (key) =>
          key === "g"
            ? Schematic.Node.GroupBox.createConfig(fields)
            : createValveConfig(),
      });

    const groupOf = async (key: string): Promise<schematic.GroupBoxNodeConfig> =>
      schematic.groupBoxNodeConfigZ.parse(await retrieveConfig(key, "g"));

    const ROW: schematic.GroupLayout = { type: "row", gap: 12, align: "start" };

    const padding = (label: string): HTMLInputElement =>
      screen.getByRole("textbox", { name: label });

    const commit = (input: HTMLInputElement, value: string): void => {
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };

    it("shows the settings of a group selected as a whole, not of its parts", async () => {
      await renderGroup();
      expect(await readTabs()).toEqual(["Arrange", "Style", "Label"]);
      expect(await screen.findByText("Group layout")).toBeDefined();
      expect(screen.getByText("Supplies")).toBeDefined();
      expect(screen.queryByLabelText("Change symbol")).toBeNull();
    });

    it("offers a locked group nothing that moves its parts", async () => {
      await renderGroup({}, ["g"]);
      expect(await readTabs()).toEqual(["Style", "Label"]);
    });

    it("stores each layout that a person picks, and none for Free", async () => {
      const { key } = await renderGroup();
      fireEvent.click(await screen.findByText("Row"));
      await expect.poll(async () => (await groupOf(key)).layout).toEqual(ROW);
      fireEvent.click(screen.getByText("Bottom"));
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toEqual({ ...ROW, align: "end" });
      fireEvent.click(screen.getByText("Column"));
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toEqual({ ...ROW, type: "column", align: "end" });
      expect(screen.getByText("Right")).toBeDefined();
      fireEvent.click(screen.getByText("Free"));
      await expect.poll(async () => (await groupOf(key)).layout).toBeUndefined();
      expect(screen.queryByText("Gap")).toBeNull();
    });

    it("starts a grid about as wide as it is tall", async () => {
      const { key, result } = await renderGroup();
      fireEvent.click(await screen.findByText("Grid"));
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toEqual({ ...ROW, type: "grid", columns: 3 });
      commit(getInputByItemLabel(result.container, "Columns"), "4");
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toMatchObject({ columns: 4 });
    });

    it("starts a grid of one column for a group with no parts", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["g"],
        createConfig: () => Schematic.Node.GroupBox.createConfig(),
      });
      fireEvent.click(await screen.findByText("Grid"));
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toEqual({ ...ROW, type: "grid", columns: 1 });
    });

    it("offers no Align and no spacing for the parts of a group with a layout", async () => {
      await renderProperties({
        nodeKeys: ["g", "n1", "n2", "n3"],
        sessionState: { selected: ["n1", "n2", "n3"] },
        parents: { n1: "g", n2: "g", n3: "g" },
        createConfig: (key) =>
          key === "g"
            ? Schematic.Node.GroupBox.createConfig({ layout: ROW })
            : createValveConfig(),
      });
      await screen.findByText("Rotate");
      expect(screen.queryByText("Align")).toBeNull();
      expect(screen.queryByText("Spacing")).toBeNull();
    });

    it("stores the gap", async () => {
      const { key, result } = await renderGroup({ layout: ROW });
      await screen.findByText("Gap");
      commit(getInputByItemLabel(result.container, "Gap"), "24");
      await expect
        .poll(async () => (await groupOf(key)).layout)
        .toEqual({ ...ROW, gap: 24 });
    });

    it("rotates the parts of a free group, and of no laid out one", async () => {
      const { key, result } = await renderGroup();
      await screen.findByText("Rotate");
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      const turned = location.rotate("left", "clockwise");
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).orientation)
        .toEqual(turned);
      fireEvent.click(screen.getByText("Row"));
      await waitFor(() => expect(screen.queryByText("Rotate")).toBeNull());
    });

    it("sets the padding in pairs of sides, or each side by itself", async () => {
      const { key } = await renderGroup();
      await screen.findByText("Padding");
      commit(padding("Top and bottom padding"), "10");
      const pair = { top: 10, right: 0, bottom: 10, left: 0 };
      await expect.poll(async () => (await groupOf(key)).padding).toEqual(pair);
      fireEvent.click(screen.getByLabelText("Set each side"));
      commit(padding("Top padding"), "30");
      await expect
        .poll(async () => (await groupOf(key)).padding)
        .toEqual({ ...pair, top: 30 });
      fireEvent.click(screen.getByLabelText("Set each side"));
      expect(padding("Top and bottom padding").value).toBe("");
      expect(padding("Top and bottom padding").placeholder).toBe("Mixed");
      expect(padding("Left and right padding").value).toBe("0");
    });

    it("opens with a field for each side when opposite sides differ", async () => {
      await renderGroup({ padding: { top: 40, right: 20, bottom: 20, left: 20 } });
      await screen.findByText("Padding");
      expect(
        ["Top", "Right", "Bottom", "Left"].map((s) => padding(`${s} padding`).value),
      ).toEqual(["40", "20", "20", "20"]);
    });

    it("gives the group its padding from its look until a person sets one", async () => {
      await renderGroup();
      await screen.findByText("Padding");
      expect(padding("Left and right padding").value).toBe("0");
      await openTab("Style");
      await screen.findByText("Appearance");
      setRoleColor("Fill", RED);
      await openTab("Arrange");
      await waitFor(() => expect(padding("Left and right padding").value).toBe("16"));
    });

    it("stores the fill, the border, and the radius", async () => {
      const { key, result } = await renderGroup();
      await openTab("Style");
      await screen.findByText("Appearance");
      expect(getInputByItemLabel(result.container, "Border radius").value).toBe("9");
      setRoleColor("Fill", RED);
      setRoleColor("Border", BLUE);
      commit(getInputByItemLabel(result.container, "Border radius"), "4");
      await expect
        .poll(async () => await groupOf(key))
        .toMatchObject({
          fillColor: fixed(RED),
          strokeColor: fixed(BLUE),
          borderRadius: 4,
        });
    });

    it("edits the name and the label", async () => {
      const { key, result } = await renderGroup();
      await openTab("Label");
      fireEvent.change(getInputByItemLabel(result.container, "Name"), {
        target: { value: "Power" },
      });
      await waitFor(async () =>
        expect(await retrieveNames(key)).toMatchObject({ g: "Power" }),
      );
      expect(getSwitch("Show").checked).toBe(true);
      fireEvent.click(getSwitch("Show"));
      await expect
        .poll(async () => (await groupOf(key)).label)
        .toMatchObject({ hidden: true });
    });
  });

  describe("multi-element colors", () => {
    it("sets the main color of every box whose stroke is auto", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBoxConfig,
      });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(getHexInput("Color").placeholder).toBe("Auto");
      setRoleColor("Color", RED);
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => fixedHexOf(c.strokeColor)),
        )
        .toEqual([RED, RED]);
    });

    it("sends only the field that the edit changes", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBoxConfig,
      });
      await openTab("Style");
      await screen.findByText("Colors");
      const send = spyOnSend(client);
      onTestFinished(() => send.mockRestore());
      setRoleColor("Color", RED);
      await waitFor(() =>
        expect(dispatchesTo(send, "/schematic/dispatch", key)[0]).toMatchObject({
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
      await openTab("Style");
      await screen.findByText("Colors");
      expect(getHexInput("Color").placeholder).toBe("Mixed");
      expect(getHexInput("Color").value).toBe("");
    });

    it("shows the shared stroke when every selected symbol has it", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => ({ ...createBoxConfig(), strokeColor: fixed(RED) }),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(getHexInput("Color").value).toBe("ff0000");
    });

    it("clears the stroke on every selected symbol with Auto", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => ({
          ...createBoxConfig(),
          strokeColor: fixed(key === "n1" ? RED : GREEN),
        }),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      clearRoleColor("Color");
      await expect
        .poll(async () =>
          (
            await Promise.all([retrieveConfig(key, "n1"), retrieveConfig(key, "n2")])
          ).map((c) => c.strokeColor),
        )
        .toEqual([undefined, undefined]);
    });

    it("shows the fill that auto-filled buttons paint as their color", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => Schematic.Node.createConfig({ variant: "button" }),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(getHexInput("Color").placeholder).toBe("Auto");
      const swatch = getHexInput("Color")
        .closest(".lyra-color-input")
        ?.querySelector<HTMLElement>(".lyra-color-swatch");
      assertDefined(swatch);
      expect(swatch.style.getPropertyValue("--pluto-swatch-color")).not.toBe(
        "#00000000",
      );
    });

    it("shows the gray that gauges with no color fill with as their color", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => Schematic.Node.createConfig({ variant: "gauge" }),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      await waitFor(() =>
        expect(shownColor("Color")).toBe(color.hex(LIGHT.colors.gray.l9)),
      );
    });

    it("shows Auto when kinds with different auto colors are all on Auto", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          key === "n1"
            ? Schematic.Node.createConfig({ variant: "button" })
            : createBoxConfig(),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(getHexInput("Color").placeholder).toBe("Auto");
    });

    it("writes one pick of Color to the main color of each kind", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          key === "n1"
            ? Schematic.Node.createConfig({ variant: "button" })
            : createBoxConfig(),
      });
      await openTab("Style");
      await screen.findByText("Colors");
      setRoleColor("Color", RED);
      await expect
        .poll(async () => fixedHexOf((await retrieveConfig(key, "n2")).strokeColor))
        .toBe(RED);
      const [button, box] = await Promise.all([
        retrieveConfig(key, "n1"),
        retrieveConfig(key, "n2"),
      ]);
      expect([fixedHexOf(button.fillColor), fixedHexOf(box.fillColor)]).toEqual([
        RED,
        undefined,
      ]);
    });

    it("writes a fill only to the symbols that have one", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => (key === "n1" ? createBoxConfig() : createValveConfig()),
      });
      await openTab("Style");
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
      await openTab("Style");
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

    it("lists no color of another project", async () => {
      const other = await client.projects.create({ name: uniqueName("project") });
      const [shared, foreign] = await client.colors.create([
        { name: uniqueName("color"), light: GREEN },
        { name: uniqueName("color"), light: BLUE, project: other.key },
      ]);
      await renderProperties({ nodeKeys: ["n1", "n2"], createConfig: createBoxConfig });
      await openTab("Style");
      await screen.findByText("Colors");
      fireEvent.click(getSwatches("Fill")[0]);
      expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
      expect(screen.queryByRole("button", { name: foreign.name })).toBeNull();
    });

    it("hides the roles that no selected symbol has", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"] });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(screen.queryByLabelText("Fill")).toBeNull();
      expect(screen.queryByLabelText("Text")).toBeNull();
    });

    it("lists only stored colors in Selection", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"] });
      await openTab("Style");
      await screen.findByText("Colors");
      expect(screen.queryByText("Selection")).toBeNull();
    });

    it("recolors the node color of symbol nodes", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => ({ ...createValveConfig(), color: fixed(RED) }),
      });
      await openTab("Style");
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
        createConfig: createValveConfig,
      });
      await openTab("Style");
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
          if (key === "n2") return { ...createValveConfig(), color: fixed(RED) };
          return { ...createBoxConfig(), fillColor: fixed(GREEN) };
        },
      });
      await openTab("Style");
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
      await openTab("Style");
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
      await openTab("Telemetry");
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

    it("shows Mixed when the selected timeouts differ", async () => {
      const { result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => ({
          ...createValveConfig(),
          stalenessTimeout: TimeSpan.seconds(key === "n1" ? 3 : 7).nanoseconds,
        }),
      });
      await openTab("Telemetry");
      await screen.findByText("Staleness");
      const input = getInputByItemLabel(result.container, "Timeout");
      expect(input.value).toBe("");
      expect(input.placeholder).toBe("Mixed");
    });

    it("hides the control icon of every selected symbol that has one", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        createConfig: (key) =>
          key === "n3"
            ? createBoxConfig()
            : Schematic.Node.createConfig({ variant: "button" }),
      });
      await openTab("Control");
      await screen.findByText("2 of 3");
      fireEvent.click(getInputByItemLabel(result.container, "Control icon"));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2"].map(async (k) => (await retrieveConfig(key, k)).control),
            ),
        )
        .toMatchObject([{ hidden: true }, { hidden: true }]);
      expect((await retrieveConfig(key, "n3")).control).toBeUndefined();
    });

    it("hides the readout of every selected symbol that can show one", async () => {
      const createConfig = (key: string): Record<string, unknown> =>
        Schematic.Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name: key === "n3" ? "regulator" : "valve" },
        });
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        createConfig,
      });
      await openTab("Telemetry");
      await screen.findByText("2 of 3");
      fireEvent.click(getInputByItemLabel(result.container, "Show readout"));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2", "n3"].map(async (k) => await readoutHiddenOf(key, k)),
            ),
        )
        .toEqual([true, true, undefined]);
    });

    it("shows and hides a selection by the default of each symbol", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          Schematic.Node.createConfig({
            variant: "symbol",
            spec: { type: "builtin", name: key === "n1" ? "valve" : "switch" },
          }),
      });
      await openTab("Telemetry");
      await screen.findByText("Show readout");
      const hidden = async (): Promise<Array<boolean | undefined>> =>
        await Promise.all(["n1", "n2"].map(async (k) => await readoutHiddenOf(key, k)));
      const input = getInputByItemLabel(result.container, "Show readout");
      // The switch shows the first readout, which a valve shows by default.
      expect(input.checked).toBe(true);
      fireEvent.click(input);
      await expect.poll(hidden).toEqual([true, undefined]);
      fireEvent.click(input);
      await expect.poll(hidden).toEqual([undefined, false]);
    });

    it("counts a custom symbol in the readouts only with a state that names entries", async () => {
      const create = async (states: schematic.symbol.State[]) => {
        const payload = createSymbolPayload(uniqueName("custom"));
        return await client.schematics.symbols.create({
          ...payload,
          data: { ...payload.data, states },
        });
      };
      const valve = Schematic.Node.BUILTINS.get("valve");
      assertDefined(valve);
      const symbols: Record<string, schematic.symbol.Symbol> = {
        n1: await create(valve.states),
        n2: await create([]),
      };
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        createConfig: (key) =>
          Schematic.Node.createConfig({
            variant: "symbol",
            spec:
              key in symbols
                ? { type: "custom", key: symbols[key].key }
                : { type: "builtin", name: "valve" },
          }),
      });
      await openTab("Telemetry");
      await screen.findByText("2 of 3");
      fireEvent.click(getInputByItemLabel(result.container, "Show readout"));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2", "n3"].map(async (k) => await readoutHiddenOf(key, k)),
            ),
        )
        .toEqual([true, undefined, true]);
    });

    it("hides the Telemetry tab when no selected symbol has staleness", async () => {
      await renderProperties({ nodeKeys: ["n1", "n2"], createConfig: createBoxConfig });
      await screen.findByRole("tab", { name: "Style" });
      expect(screen.queryByRole("tab", { name: "Telemetry" })).toBeNull();
    });

    it("notes how many of the selection a section edits", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) => (key === "n1" ? createValveConfig() : createBoxConfig()),
      });
      await openTab("Telemetry");
      await screen.findByText("Staleness");
      // The readout and the staleness.
      expect(screen.getAllByText("1 of 2")).toHaveLength(2);
    });

    it("shows one coverage control and no accessory menu for a single jacket", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["jacket"],
        createConfig: () => ({ ...createTankConfig(), jacketCoverage: 70 }),
      });
      await openTab("Style");
      expect(await screen.findAllByText("Coverage")).toHaveLength(1);
      expect(screen.queryByText("Accessories")).toBeNull();
      const input = getInputByItemLabel(result.container, "Coverage");
      fireEvent.change(input, { target: { value: "90" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "jacket")).jacketCoverage)
        .toBe(90);
    });

    it("adds a jacket through the tank properties and exposes separate coverage", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["tank"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      fireEvent.click(await screen.findByRole("button", { name: "Jacket" }));
      await expect
        .poll(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          return nodes.filter(
            (n) => n.config.variant === "tank" && n.config.jacketCoverage != null,
          ).length;
        })
        .toBe(1);
      expect((await retrieveConfig(key, "tank")).jacketCoverage).toBeUndefined();
    });

    it("keeps tank fields editable with a coil, including the smallest usable size", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["tank"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      const coil = await screen.findByRole("button", { name: "Coil" });
      fireEvent.click(coil);
      await waitFor(() => expect(coil.hasAttribute("aria-disabled")).toBe(true));
      for (const [label, value] of [
        ["Width", "10"],
        ["Height", "80"],
      ]) {
        const input = getInputByItemLabel(result.container, label);
        fireEvent.change(input, { target: { value } });
        fireEvent.blur(input);
      }
      await expect
        .poll(async () => await retrieveConfig(key, "tank"))
        .toMatchObject({ dimensions: { width: 35, height: 80 } });
      fireEvent.click(await screen.findByRole("button", { name: "Jacket" }));
      await expect
        .poll(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          return nodes.map((n) => n.config);
        })
        .toContainEqual(
          expect.objectContaining({
            variant: "tank",
            jacketCoverage: 75,
            dimensions: { width: 67, height: 76 },
          }),
        );
    });

    it("disables a coil on a small tank without changing the tank", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["tank"],
        createConfig: () => ({
          ...createTankConfig(),
          dimensions: { width: 30, height: 40 },
        }),
      });
      await openTab("Style");
      expect(
        (await screen.findByRole("button", { name: "Coil" })).hasAttribute(
          "aria-disabled",
        ),
      ).toBe(true);
      expect(await retrieveConfig(key, "tank")).toMatchObject({
        dimensions: { width: 30, height: 40 },
      });
    });

    it("changes only the jackets and coils in a selection with a tank", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["tank", "jacket", "coil"],
        createConfig: (k) =>
          k === "tank"
            ? createTankConfig()
            : k === "jacket"
              ? { ...createTankConfig(), jacketCoverage: 60 }
              : createCoilConfig(),
      });
      await openTab("Style");
      await screen.findByText("Coil");
      for (const [label, value] of [
        ["Coverage", "80"],
        ["Turns", "3"],
        ["Tube size", "2"],
      ]) {
        const input = getInputByItemLabel(result.container, label);
        fireEvent.change(input, { target: { value } });
        fireEvent.blur(input);
      }
      await expect
        .poll(async () => await retrieveConfig(key, "jacket"))
        .toMatchObject({ jacketCoverage: 80 });
      await expect
        .poll(async () => await retrieveConfig(key, "coil"))
        .toMatchObject({ turns: 3, tubeSize: 2 });
      expect((await retrieveConfig(key, "tank")).jacketCoverage).toBeUndefined();
    });

    it("limits the probe depth of a scaled transmitter to the width of its pipe", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["a", "b"],
        sessionState: { selected: ["a"] },
        edges: [
          {
            key: "e",
            source: { node: "a", param: "1" },
            target: { node: "b", param: "2" },
            config: { variant: "pipe", strokeWidth: 1 },
          },
        ],
        createConfig: (k) =>
          k === "b"
            ? createValveConfig()
            : schematic.symbolNodeConfigZ.parse({
                variant: "symbol",
                spec: { type: "builtin", name: "temperature_transmitter" },
                scale: 2,
              }),
      });
      await openTab("Style");
      await screen.findByText("Probe depth");
      const input = getInputByItemLabel(result.container, "Probe depth");
      fireEvent.change(input, { target: { value: "90" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "a")).probeDepth)
        .toBe(3);
      expect(input.value).toBe("6");
    });

    it.each([["coil"], ["coil", "other"], ["coil", "tank"]].map((keys) => [keys]))(
      "leaves room for one turn in the scale of %j",
      async (nodeKeys) => {
        const { key, result } = await renderProperties({
          nodeKeys,
          createConfig: (k) => (k === "tank" ? createTankConfig() : createCoilConfig()),
        });
        await openTab("Style");
        await screen.findByText("Scale");
        const input = getInputByItemLabel(result.container, "Scale");
        fireEvent.change(input, { target: { value: "5" } });
        fireEvent.blur(input);
        await expect
          .poll(async () => (await retrieveConfig(key, "coil")).scale)
          .toBe(0.28);
        await waitFor(() => expect(input.value).toBe("28"));
      },
    );

    it("lets a fitted coil change its winding while the tank sets its scale", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["assembly", "tank", "coil"],
        parents: { tank: "assembly", coil: "assembly" },
        sessionState: { selected: ["coil"] },
        createConfig: (key) => {
          if (key === "assembly") return { variant: "group_box", assembly: true };
          if (key === "tank")
            return { ...createTankConfig(), dimensions: { width: 125, height: 160 } };
          return createCoilConfig();
        },
      });
      await openTab("Style");
      await screen.findByText("Coil depth");
      expect(screen.queryByText("Scale")).toBeNull();
      expect(screen.getByText(/enlarge the tank/)).toBeDefined();
      const input = getInputByItemLabel(result.container, "Coil depth");
      fireEvent.change(input, { target: { value: "75" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => await retrieveConfig(key, "coil"))
        .toMatchObject({
          coilDepth: 75,
          scale: 1,
        });
    });

    it("scales the ordinary group's coil without rescaling a fitted coil", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["assembly", "tank", "fitted", "group", "loose"],
        parents: { tank: "assembly", fitted: "assembly", loose: "group" },
        sessionState: { selected: ["fitted", "loose"] },
        createConfig: (key) => {
          if (key === "assembly" || key === "group")
            return { variant: "group_box", assembly: key === "assembly" };
          if (key === "tank")
            return { ...createTankConfig(), dimensions: { width: 125, height: 160 } };
          return { ...createCoilConfig(), scale: key === "loose" ? 2 : 1 };
        },
      });
      await openTab("Style");
      await screen.findByText("Scale");
      const input = getInputByItemLabel(result.container, "Scale");
      expect(input.value).toBe("200");
      fireEvent.change(input, { target: { value: "150" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "loose")).scale)
        .toBe(1.5);
      expect((await retrieveConfig(key, "fitted")).scale).toBe(1);
    });

    it("excludes pipe fittings from both scale limits and edits", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["coil", "vent"],
        createConfig: (k) =>
          k === "coil"
            ? createCoilConfig()
            : schematic.symbolNodeConfigZ.parse({
                variant: "symbol",
                spec: { type: "builtin", name: "vent" },
                scale: 2,
              }),
      });
      await openTab("Style");
      await screen.findByText("Scale");
      const input = getInputByItemLabel(result.container, "Scale");
      expect(input.value).toBe("100");
      fireEvent.change(input, { target: { value: "5" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "coil")).scale)
        .toBe(0.28);
      expect((await retrieveConfig(key, "vent")).scale).toBe(2);
    });

    it("limits only the coil when scaling a mixed selection in one edit", async () => {
      const nodeKeys = ["coil", "valve", "tank"];
      const { key, result } = await renderProperties({
        nodeKeys,
        createConfig: (k) =>
          k === "tank"
            ? createTankConfig()
            : k === "valve"
              ? createValveConfig()
              : createCoilConfig(),
      });
      const scales = async () => {
        const configs = client.schematics.configsOf(
          await client.schematics.retrieve(key),
        );
        return nodeKeys.map((k) => {
          const config = configs[k];
          return "scale" in config ? config.scale : undefined;
        });
      };
      await openTab("Style");
      await screen.findByText("Scale");
      const input = getInputByItemLabel(result.container, "Scale");
      fireEvent.change(input, { target: { value: "10" } });
      fireEvent.blur(input);
      await expect.poll(scales).toEqual([0.28, 0.1, undefined]);
      await waitFor(() =>
        expect([input.value, input.placeholder]).toEqual(["", "Mixed"]),
      );
      await act(async () => {
        await client.schematics.undo(key);
      });
      await expect.poll(scales).toEqual([1, 1, undefined]);
    });

    it("scrubs mixed shaft lengths by a shared distance and types an exact length", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["a", "b", "v"],
        createConfig: (k) =>
          k === "v"
            ? createValveConfig()
            : schematic.symbolNodeConfigZ.parse({
                variant: "symbol",
                spec: { type: "builtin", name: "agitator" },
                shaftLength: 50,
                scale: k === "a" ? 1 : 2,
              }),
      });
      await openTab("Style");
      const section = (await screen.findByText("Agitator")).closest(
        ".lyra-form-section",
      );
      expect(section?.textContent).toContain("2 of 3");
      const input = getInputByItemLabel(result.container, "Shaft length");
      expect(input.placeholder).toBe("Mixed");
      const shafts = async () =>
        await Promise.all(
          ["a", "b", "v"].map(async (k) => (await retrieveConfig(key, k)).shaftLength),
        );
      const { release } = dragHandle(input, 15 + 41);
      release();
      await expect.poll(shafts).toEqual([60, 55, undefined]);
      fireEvent.change(input, { target: { value: "79.5" } });
      fireEvent.blur(input);
      await expect.poll(shafts).toEqual([80, 40, undefined]);
      await waitFor(() => expect(input.value).toBe("80"));
    });

    it("applies a symbol scale to every selected symbol", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await openTab("Style");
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
      await openTab("Style");
      await screen.findByText("Colors");
      expect(screen.queryByText("Symbol size")).toBeNull();
    });
  });

  describe("containers", () => {
    const WALL: schematic.Wall = {
      kind: "sealed",
      outline: { type: "builtin", name: "outline_can" },
      dimensions: { width: 300, height: 200 },
    };
    const createContainerConfig = (key: string): Record<string, unknown> =>
      key === "c"
        ? Schematic.Node.createConfig({ variant: "group_box", wall: WALL })
        : createValveConfig();
    const wallOf = async (key: string): Promise<schematic.Wall | undefined> =>
      schematic.groupBoxNodeConfigZ.parse(await retrieveConfig(key, "c")).wall;

    it("edits only the name of an assembly", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["g"],
        createConfig: () => Schematic.Node.GroupBox.createConfig({ assembly: true }),
      });
      expect(await screen.findByText("Group")).toBeDefined();
      expect(screen.queryByText("Sealed")).toBeNull();
      fireEvent.change(getInputByItemLabel(result.container, "Name"), {
        target: { value: "Pump skid" },
      });
      await waitFor(async () =>
        expect(await retrieveNames(key)).toEqual({ g: "Pump skid" }),
      );
    });

    it("shows the wall and outline of a container selected alone", async () => {
      await renderProperties({ nodeKeys: ["c"], createConfig: createContainerConfig });
      expect(await screen.findByText("Container")).toBeDefined();
      expect(screen.getByText("Sealed")).toBeDefined();
      expect(screen.getByText("Can")).toBeDefined();
    });

    it("gives a built-in outline the outline of the kind of wall a person picks", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["c"],
        createConfig: createContainerConfig,
      });
      fireEvent.click(await screen.findByText("Sealed"));
      fireEvent.click(await screen.findByText("Enclosure"));
      await expect
        .poll(async () => await wallOf(key))
        .toEqual({
          ...WALL,
          kind: "enclosure",
          outline: { type: "builtin", name: "outline_cabinet" },
        });
    });

    it("keeps an outline that a person picked when the kind of wall changes", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["c"],
        createConfig: createContainerConfig,
      });
      fireEvent.click(await screen.findByText("Can"));
      fireEvent.click(await screen.findByText("Cabinet"));
      await expect
        .poll(async () => (await wallOf(key))?.outline)
        .toEqual({ type: "builtin", name: "outline_cabinet" });
      fireEvent.click(screen.getByText("Sealed"));
      fireEvent.click(await screen.findByText("Shield"));
      await expect
        .poll(async () => await wallOf(key))
        .toEqual({
          ...WALL,
          kind: "shield",
          outline: { type: "builtin", name: "outline_cabinet" },
        });
    });

    it("sets a custom symbol as the outline", async () => {
      const symbol = await client.schematics.symbols.create(
        createSymbolPayload(uniqueName("Vehicle")),
      );
      const { key } = await renderProperties({
        nodeKeys: ["c"],
        createConfig: createContainerConfig,
      });
      fireEvent.click(await screen.findByText("Can"));
      fireEvent.click(await screen.findByText("Custom symbol"));
      fireEvent.click(await screen.findByText("Select symbol"));
      // Other specs leave symbols on the Core, so the picker searches for this one.
      await pickOption(symbol.name, "Search symbols...");
      await expect
        .poll(async () => (await wallOf(key))?.outline)
        .toEqual({ type: "custom", key: symbol.key });
    });

    it("shows the wall of a container in the Style tab of its selection", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["c", "v"],
        createConfig: createContainerConfig,
        parents: { v: "c" },
      });
      await openTab("Style");
      expect(await screen.findByText("Container")).toBeDefined();
      fireEvent.click(screen.getByText("Sealed"));
      fireEvent.click(await screen.findByText("Scope"));
      await expect.poll(async () => (await wallOf(key))?.kind).toBe("scope");
    });

    it("shows the wall of the outer container when it holds another one", async () => {
      const INNER: schematic.Wall = {
        kind: "shield",
        outline: { type: "builtin", name: "outline_cabinet" },
        dimensions: { width: 120, height: 80 },
      };
      const { key } = await renderProperties({
        nodeKeys: ["c", "i", "v"],
        createConfig: (k) =>
          k === "i"
            ? Schematic.Node.createConfig({ variant: "group_box", wall: INNER })
            : createContainerConfig(k),
        parents: { i: "c", v: "i" },
      });
      await openTab("Style");
      expect(await screen.findByText("Container")).toBeDefined();
      fireEvent.click(screen.getByText("Sealed"));
      fireEvent.click(await screen.findByText("Scope"));
      await expect.poll(async () => (await wallOf(key))?.kind).toBe("scope");
    });
  });

  describe("pipe ends", () => {
    const createSymbolConfig =
      (name: string, ends?: schematic.Ends) => (): Record<string, unknown> =>
        schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name },
          ends,
        });

    // sectionOf returns the section of the properties that a heading names.
    const sectionOf = (title: string): HTMLElement => {
      const section = screen
        .getByText(title)
        .closest<HTMLElement>(".lyra-form-section");
      assertDefined(section);
      return section;
    };

    it("sets the schematic's pipe ends while nothing is selected", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        sessionState: { selected: [] },
      });
      fireEvent.click(await screen.findByText("Plain"));
      fireEvent.click(await screen.findByText("Flanged"));
      await expect
        .poll(async () => (await client.schematics.retrieve(key)).ends)
        .toBe("flanged");
    });

    it("shows Mixed and marks no option when the selected pipe ends differ", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          createSymbolConfig("valve", key === "n1" ? "welded" : "flanged")(),
      });
      await openTab("Style");
      await screen.findByText("Pipe ends");
      const section = sectionOf("Pipe ends");
      expect(within(section).getByText("Mixed")).toBeTruthy();
      expect(within(section).queryByText("Schematic default")).toBeNull();
    });

    it("sets the pipe ends of every selected symbol but no line part", async () => {
      const names: Record<string, string> = {
        n1: "valve",
        n2: "solenoid_valve",
        n3: "flange",
      };
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3"],
        createConfig: (k) => createSymbolConfig(names[k])(),
      });
      await openTab("Style");
      await screen.findByText("Pipe ends");
      const section = sectionOf("Pipe ends");
      expect(within(section).getByText("2 of 3")).toBeTruthy();
      fireEvent.click(within(section).getByText("Schematic default"));
      fireEvent.click(await screen.findByText("Welded"));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2", "n3"].map(async (k) => (await retrieveConfig(key, k)).ends),
            ),
        )
        .toEqual(["welded", "welded", undefined]);
    });

    it("sets the pipe ends of T and cross tees but no olet or block tee", async () => {
      const names: Record<string, string> = {
        n1: "t_junction",
        n2: "cross_junction",
        n3: "olet_tee",
        n4: "block_tee",
      };
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2", "n3", "n4"],
        createConfig: (k) => createSymbolConfig(names[k])(),
      });
      await openTab("Style");
      await screen.findByText("Pipe ends");
      const section = sectionOf("Pipe ends");
      expect(within(section).getByText("2 of 4")).toBeTruthy();
      fireEvent.click(within(section).getByText("Schematic default"));
      fireEvent.click(await screen.findByText("Welded"));
      await expect
        .poll(
          async () =>
            await Promise.all(
              ["n1", "n2", "n3", "n4"].map(
                async (k) => (await retrieveConfig(key, k)).ends,
              ),
            ),
        )
        .toEqual(["welded", "welded", undefined, undefined]);
    });
  });

  describe("valve parts", () => {
    const createBuiltinConfig =
      (names: Record<string, string>) =>
      (key: string): Record<string, unknown> =>
        schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: names[key] },
        });

    // valveSection returns the section that holds the Body field.
    const valveSection = (): HTMLElement => {
      const section = screen
        .getByText("Body")
        .closest<HTMLElement>(".lyra-form-section");
      assertDefined(section);
      return section;
    };

    const triggerOf = (part: "Body" | "Actuator"): HTMLElement =>
      within(valveSection()).getByRole("button", { name: new RegExp(`^${part}`) });

    it("swaps the valve of one node and takes the swap back in one undo", async () => {
      const active = schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "local", value: 1 },
      });
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: (k) => ({
          ...createBuiltinConfig({ n1: "gate_valve" })(k),
          states: [active],
        }),
        names: { n1: "Gate valve" },
      });
      await openTab("Style");
      await screen.findByText("Body");
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "Pneumatic" }));
      const read = async () => {
        const config = schematic.symbolNodeConfigZ.parse(
          await retrieveConfig(key, "n1"),
        );
        return {
          spec: config.spec,
          name: (await retrieveNames(key)).n1,
          states: config.states,
        };
      };
      await expect.poll(read).toEqual({
        spec: { type: "builtin", name: "gate_valve_pneumatic" },
        name: "Gate valve",
        states: [active],
      });
      await waitFor(() =>
        expect(triggerOf("Actuator").textContent).toContain("Pneumatic"),
      );
      await act(async () => {
        await client.schematics.undo(key);
      });
      await expect.poll(read).toEqual({
        spec: { type: "builtin", name: "gate_valve" },
        name: "Gate valve",
        states: [active],
      });
    });

    it("renames a valve that still has the default name of the old one", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createBuiltinConfig({ n1: "gate_valve" }),
        names: { n1: "Gate valve" },
      });
      await openTab("Style");
      await screen.findByText("Body");
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "Solenoid" }));
      await expect
        .poll(async () => await retrieveNames(key))
        .toEqual({ n1: "Solenoid" });
    });

    it("shows Mixed for a part that the selected valves do not share", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({
          n1: "solenoid_valve",
          n2: "ball_valve_solenoid",
        }),
      });
      await openTab("Style");
      await screen.findByText("Body");
      expect(triggerOf("Body").textContent).toContain("Mixed");
      expect(triggerOf("Actuator").textContent).toContain("Solenoid");
    });

    it("sets the body of every selected valve and keeps each actuator", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({
          n1: "solenoid_valve",
          n2: "ball_valve_pneumatic",
        }),
      });
      await openTab("Style");
      await screen.findByText("Body");
      fireEvent.click(triggerOf("Body"));
      fireEvent.click(await screen.findByRole("option", { name: "Globe" }));
      await expect
        .poll(async () =>
          (
            await Promise.all(
              ["n1", "n2"].map(async (k) => (await retrieveConfig(key, k)).spec),
            )
          ).map((spec) => (spec as { name: string }).name),
        )
        .toEqual(["globe_valve_solenoid", "globe_valve_pneumatic"]);
    });

    it("edits only the valves of the grid and says how many", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({ n1: "valve", n2: "check_valve" }),
      });
      await openTab("Style");
      await screen.findByText("Body");
      expect(within(valveSection()).getByText("1 of 2")).toBeTruthy();
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "Motor" }));
      await expect
        .poll(async () =>
          (
            await Promise.all(
              ["n1", "n2"].map(async (k) => (await retrieveConfig(key, k)).spec),
            )
          ).map((spec) => (spec as { name: string }).name),
        )
        .toEqual(["gate_valve_motor", "check_valve"]);
    });

    it("shows no valve parts when no selected valve is in the grid", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({ n1: "check_valve", n2: "relief_valve" }),
      });
      await openTab("Style");
      await screen.findByText("Symbol size");
      expect(screen.queryByText("Body")).toBeNull();
    });

    const namesOf = async (key: string, nodeKeys: string[]): Promise<string[]> =>
      (await Promise.all(nodeKeys.map(async (k) => await retrieveConfig(key, k)))).map(
        (config) => Schematic.Node.symbolKey(schematic.nodeConfigZ.parse(config)),
      );

    it("disables Body when the valves put their ports in different places", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({
          n1: "solenoid_valve",
          n2: "three_way_valve_solenoid",
        }),
      });
      await openTab("Style");
      await screen.findByText("Body");
      expect({
        disabled: triggerOf("Body").getAttribute("aria-disabled"),
        body: triggerOf("Body").textContent,
      }).toEqual({ disabled: "true", body: expect.stringContaining("Mixed") });
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "Motor" }));
      await expect
        .poll(async () => await namesOf(key, ["n1", "n2"]))
        .toEqual(["gate_valve_motor", "three_way_valve_motor"]);
    });

    it("keeps a line on an actuator handle that a pick of None removes", async () => {
      // Change symbol keeps a line whose handle the new symbol lacks, as a pick does.
      const handleOf = (name: string): boolean =>
        Schematic.Node.BUILTINS.get(name)?.handles.some((h) => h.key === "4") === true;
      expect([handleOf("solenoid_valve"), handleOf("gate_valve")]).toEqual([
        true,
        false,
      ]);
      const line = {
        key: "e1",
        source: { node: "n1", param: "4" },
        target: { node: "n2", param: "1" },
      };
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: createBuiltinConfig({ n1: "solenoid_valve", n2: "gate_valve" }),
        sessionState: { selected: ["n1"] },
        edges: [{ ...line, config: schematic.edgeConfigZ.parse({ variant: "pipe" }) }],
      });
      const lineOf = async () => {
        const { edges } = await client.schematics.retrieve(key);
        return edges.map(({ key, source, target }) => ({ key, source, target }));
      };
      await openTab("Style");
      await screen.findByText("Body");
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "None" }));
      await expect.poll(async () => await namesOf(key, ["n1"])).toEqual(["gate_valve"]);
      expect(await lineOf()).toEqual([line]);
      await waitFor(() => expect(triggerOf("Actuator").textContent).toContain("None"));
      fireEvent.click(triggerOf("Actuator"));
      fireEvent.click(await screen.findByRole("option", { name: "Solenoid" }));
      await expect
        .poll(async () => await namesOf(key, ["n1"]))
        .toEqual(["solenoid_valve"]);
      expect(await lineOf()).toEqual([line]);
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
            symbolSet: "full",
            changing: false,
          },
        },
      });
    };

    it("writes a stroke width edit to the edge config", async () => {
      const { key } = await renderWithEdge();
      const width = await screen.findByLabelText("Width");
      const send = spyOnSend(client);
      onTestFinished(() => send.mockRestore());
      fireEvent.change(width, { target: { value: "6" } });
      fireEvent.blur(width);
      await waitFor(() =>
        expect(dispatchesTo(send, "/schematic/dispatch", key)[0]).toMatchObject({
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
      e2?: Partial<schematic.PipeEdgeConfig>;
      createConfig?: (key: string) => Record<string, unknown>;
    }

    const renderLines = async ({
      selected,
      e1 = {},
      e2 = {},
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
              config: schematic.edgeConfigZ.parse({ variant: "pipe", ...e2 }),
            },
          ],
        },
        sessionState: {
          editable: true,
          selected,
          toolbar: {
            selectedTab: "properties",
            selectedSymbolGroup: "general",
            symbolSet: "full",
            changing: false,
          },
        },
      });

    const DEFAULT_LABEL = schematic.pipeEdgeConfigZ.parse({ variant: "pipe" }).label;

    const linesOf = async (key: string, field: string): Promise<unknown[]> => {
      const [e1, e2] = await Promise.all([
        retrieveConfig(key, "e1"),
        retrieveConfig(key, "e2"),
      ]);
      return [e1[field], e2[field]];
    };

    it("shows no arrange controls for a line and a symbol that cannot turn", async () => {
      await renderLines({
        selected: ["n1", "e1"],
        createConfig: (key) =>
          key === "n1" ? createLineNodeConfig() : createValveConfig(),
      });
      await openTab("Arrange");
      await screen.findByText("Route");
      expect(screen.queryByText("Align")).toBeNull();
      expect(screen.queryByText("Rotate")).toBeNull();
    });

    it("shows the line sections and no arrange controls for lines alone", async () => {
      await renderLines({ selected: ["e1", "e2"] });
      await openTab("Arrange");
      await screen.findByText("Route");
      expect(screen.queryByText("Align")).toBeNull();
      expect(screen.queryByText("Rotate")).toBeNull();
      await openTab("Style");
      await screen.findByText("Line style");
      await openTab("Label");
      await screen.findByText("Line label");
    });

    it("starts local contents at liquid and restores a previous choice", async () => {
      const { key } = await renderLines({ selected: ["e1"] });
      await openTab("Style");
      fireEvent.click(await screen.findByText("Pipe"));
      fireEvent.click(await screen.findByText("Capillary"));
      await expect
        .poll(async () => (await retrieveConfig(key, "e1")).variant)
        .toBe("capillary");
      await openTab("Telemetry");
      fireEvent.click(await screen.findByText("Local"));
      fireEvent.click(await screen.findByText("Liquid"));
      fireEvent.click(await screen.findByText("Gas"));
      fireEvent.click(screen.getByText("Channel"));
      fireEvent.click(screen.getByText("Local"));
      await expect
        .poll(async () => (await retrieveConfig(key, "e1")).states)
        .toEqual([{ key: "contents", source: { type: "local", value: 1 } }]);
    });

    it("keeps a bound flow and removes only unsupported states when the type changes", async () => {
      const flow = schematic.stateBindingZ.parse({
        key: "flow",
        source: { type: "local", value: -8 },
      });
      const { key } = await renderLines({
        selected: ["e1"],
        e1: {
          states: [
            flow,
            schematic.stateBindingZ.parse({
              key: "contents",
              source: { type: "local", value: 2 },
            }),
          ],
        },
      });
      await openTab("Style");
      fireEvent.click(await screen.findByText("Pipe"));
      fireEvent.click(await screen.findByText("Vacuum"));
      await expect
        .poll(async () => await retrieveConfig(key, "e1"))
        .toMatchObject({
          variant: "vacuum",
          states: [flow],
        });
      expect(screen.queryByText("Color")).toBeNull();
      await openTab("Telemetry");
      await screen.findByText("Nominal");
      expect(screen.queryByText("Contents")).toBeNull();
    });

    it("sets a mixed nominal rate without replacing either source", async () => {
      const source = { type: "local" as const, value: -5 };
      const { key, result } = await renderLines({
        selected: ["e1", "e2"],
        e1: {
          states: [
            schematic.stateBindingZ.parse({
              key: "flow",
              source,
              bounds: { lower: 0, upper: 10 },
            }),
          ],
        },
      });
      await openTab("Telemetry");
      await screen.findByText("Nominal");
      const input = getInputByItemLabel(result.container, "Nominal");
      expect(input.placeholder).toBe("Mixed");
      fireEvent.change(input, { target: { value: "20" } });
      fireEvent.blur(input);
      const bounds = { lower: 0, upper: 20 };
      await expect
        .poll(async () => await linesOf(key, "states"))
        .toEqual([[{ key: "flow", source, bounds }], [{ key: "flow", bounds }]]);
    });

    it.each([DataType.BOOLEAN, DataType.UINT8])(
      "leaves a line that shows a %s channel out of a nominal rate edit",
      async (dataType) => {
        const channel = await client.channels.create({
          name: uniqueName("flow"),
          dataType,
          virtual: true,
        });
        const flow = schematic.stateBindingZ.parse({
          key: "flow",
          source: { type: "channel", key: channel.key },
        });
        const { key, result } = await renderLines({
          selected: ["e1", "e2"],
          e1: { states: [flow] },
        });
        await openTab("Telemetry");
        await screen.findByText("1 of 2");
        const input = getInputByItemLabel(result.container, "Nominal");
        fireEvent.change(input, { target: { value: "20" } });
        fireEvent.blur(input);
        await expect
          .poll(async () => await linesOf(key, "states"))
          .toEqual([[flow], [{ key: "flow", bounds: { lower: 0, upper: 20 } }]]);
      },
    );

    it("leaves a line whose channel type is not known out of a nominal rate edit", async () => {
      const channel = await client.channels.create({
        name: uniqueName("flow"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await client.channels.delete(channel.key);
      const flow = schematic.stateBindingZ.parse({
        key: "flow",
        source: { type: "channel", key: channel.key },
      });
      const { key, result } = await renderLines({
        selected: ["e1", "e2"],
        e1: { states: [flow] },
      });
      await openTab("Telemetry");
      await screen.findByText("1 of 2");
      const input = getInputByItemLabel(result.container, "Nominal");
      fireEvent.change(input, { target: { value: "20" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => await linesOf(key, "states"))
        .toEqual([[flow], [{ key: "flow", bounds: { lower: 0, upper: 20 } }]]);
    });

    it("gives lines in two units a nominal rate each", async () => {
      const flowIn = async (unit: string) => {
        const { key } = await client.channels.create({
          name: uniqueName("flow"),
          dataType: DataType.FLOAT32,
          virtual: true,
          unit,
        });
        return schematic.stateBindingZ.parse({
          key: "flow",
          source: { type: "channel", key },
        });
      };
      const [slow, fast] = [await flowIn("g/s"), await flowIn("kg/s")];
      const { key } = await renderLines({
        selected: ["e1", "e2"],
        e1: { states: [slow] },
        e2: { states: [fast] },
      });
      await openTab("Telemetry");
      const section = (await screen.findByText("kg/s")).closest<HTMLElement>(
        ".lyra-form-section",
      );
      assertDefined(section);
      const input = getInputByItemLabel(section, "Nominal");
      fireEvent.change(input, { target: { value: "20" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => await linesOf(key, "states"))
        .toEqual([[slow], [{ ...fast, bounds: { lower: 0, upper: 20 } }]]);
    });

    it("keeps the nominal rates of a pump and a pipe apart", async () => {
      const { key } = await renderLines({
        selected: ["n1", "e1"],
        createConfig: () =>
          schematic.symbolNodeConfigZ.parse({
            variant: "symbol",
            spec: { type: "builtin", name: "pump" },
          }),
      });
      await openTab("Telemetry");
      const section = (await screen.findByText("Flow")).closest<HTMLElement>(
        ".lyra-form-section",
      );
      assertDefined(section);
      const input = getInputByItemLabel(section, "Nominal");
      fireEvent.change(input, { target: { value: "0" } });
      fireEvent.blur(input);
      await expect
        .poll(async () =>
          client.schematics.configsOf(await client.schematics.retrieve(key)),
        )
        .toMatchObject({
          n1: { states: [] },
          e1: { states: [{ key: "flow", bounds: { upper: 0 } }] },
          e2: { states: [] },
        });
    });

    it("sets the staleness timeout of all selected lines", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "e2"] });
      await openTab("Telemetry");
      await screen.findByText("Timeout");
      const input = getInputByItemLabel(result.container, "Timeout");
      fireEvent.change(input, { target: { value: "7s" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => await linesOf(key, "stalenessTimeout"))
        .toEqual([7e9, 7e9]);
    });

    it("sets the type of every selected line and keeps its other fields", async () => {
      const label = {
        text: "N2",
        hidden: false,
        textStyle: SMALL,
        positions: [],
      };
      const segments = [{ direction: "x" as const, length: 20 }];
      const { key } = await renderLines({
        selected: ["e1", "e2"],
        e1: { label, segments },
      });
      await openTab("Style");
      await screen.findByText("Line style");
      fireEvent.click(screen.getByText("Pipe"));
      fireEvent.click(await screen.findByText("Hose"));
      await expect
        .poll(async () => await linesOf(key, "variant"))
        .toEqual(["hose", "hose"]);
      expect(await retrieveConfig(key, "e1")).toMatchObject({ label, segments });
    });

    it("sets the width of every selected line", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "e2"] });
      await openTab("Style");
      await screen.findByText("Line style");
      const width = getInputByItemLabel(result.container, "Width");
      fireEvent.change(width, { target: { value: "4" } });
      fireEvent.blur(width);
      await expect.poll(async () => await linesOf(key, "strokeWidth")).toEqual([4, 4]);
    });

    it("writes the label text to every selected line", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "e2"] });
      await openTab("Label");
      await screen.findByText("Line label");
      fireEvent.change(getInputByItemLabel(result.container, "Text"), {
        target: { value: "N2" },
      });
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toEqual([
          { ...DEFAULT_LABEL, text: "N2" },
          { ...DEFAULT_LABEL, text: "N2" },
        ]);
    });

    it("shows Mixed for different label texts and writes a new one to all", async () => {
      const { key, result } = await renderLines({
        selected: ["e1", "e2"],
        e1: { label: { ...DEFAULT_LABEL, text: "O2" } },
      });
      await openTab("Label");
      await screen.findByText("Line label");
      const input = getInputByItemLabel(result.container, "Text");
      expect(input.value).toBe("");
      expect(input.placeholder).toBe("Mixed");
      fireEvent.change(input, { target: { value: "N2" } });
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toEqual([
          { ...DEFAULT_LABEL, text: "N2" },
          { ...DEFAULT_LABEL, text: "N2" },
        ]);
    });

    it("shows the first line's Show value and writes a new one to all", async () => {
      const { key } = await renderLines({
        selected: ["e1", "e2"],
        e2: { label: { ...DEFAULT_LABEL, hidden: true } },
      });
      await openTab("Label");
      await screen.findByText("Line label");
      expect(getSwitch("Show").checked).toBe(true);
      fireEvent.click(getSwitch("Show"));
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toMatchObject([{ hidden: true }, { hidden: true }]);
    });

    it("sets the text style of the label of every selected line", async () => {
      const style = await createTextStyle();
      const { key } = await renderLines({
        selected: ["e1", "e2"],
        e1: { label: { ...DEFAULT_LABEL, textStyle: SMALL } },
      });
      await openTab("Label");
      await screen.findByText("Line label");
      await pickTextStyle("Mixed", style.name);
      const textStyle = { type: "named", key: style.key };
      await expect
        .poll(async () => await linesOf(key, "label"))
        .toMatchObject([{ textStyle }, { textStyle }]);
    });

    it("shows the color of a line as the Auto color of its label", async () => {
      await renderLines({
        selected: ["e1", "e2"],
        e1: { strokeColor: fixed(RED) },
        e2: { strokeColor: fixed(RED) },
      });
      await openTab("Label");
      await screen.findByText("Line label");
      await waitFor(() => expect(shownColor("Color")).toBe(RED));
    });

    it("resets the path of only the lines that have one", async () => {
      const segments = [{ direction: "x" as const, length: 20 }];
      const { key } = await renderLines({ selected: ["e1", "e2"], e1: { segments } });
      expect(await screen.findByText("Mixed")).toBeTruthy();
      const send = spyOnSend(client);
      onTestFinished(() => send.mockRestore());
      fireEvent.click(screen.getByText("Reset"));
      await expect.poll(async () => await linesOf(key, "segments")).toEqual([[], []]);
      const paths = dispatchesTo(send, "/schematic/dispatch", key)
        .flatMap(
          (req) => (req as { actions: Array<{ set?: { path: string[] } }> }).actions,
        )
        .map((a) => a.set?.path[1]);
      expect(paths).not.toContain("e2");
    });

    it("keeps line labels out of the symbol label section", async () => {
      const { key, result } = await renderLines({ selected: ["e1", "n1", "n2"] });
      await openTab("Label");
      await screen.findByText("Line label");
      const input = getInputByItemLabel(result.container, "Wrap width");
      fireEvent.change(input, { target: { value: "200" } });
      fireEvent.blur(input);
      await expect
        .poll(async () => (await retrieveConfig(key, "n1")).label)
        .toMatchObject({ maxInlineSize: 200 });
      expect((await retrieveConfig(key, "e1")).label).toEqual(DEFAULT_LABEL);
    });

    it("shows only the rotate controls for one symbol among lines", async () => {
      await renderLines({ selected: ["n1", "e1", "e2"] });
      await screen.findByText("Rotate");
      expect(screen.queryByText("Align")).toBeNull();
      expect(screen.queryByText("Rotate selection")).toBeNull();
    });
  });

  describe("multiple selection", () => {
    it("turns off space evenly for fewer than three symbols", async () => {
      const { result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Spacing");
      expect(getIconButton(result.container, "distribute-x").ariaDisabled).toBe("true");
      expect(getIconButton(result.container, "distribute-y").ariaDisabled).toBe("true");
      expect(screen.getByLabelText("Gap across")).toBeTruthy();
    });

    it("rotates every selected symbol's orientation", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await screen.findByText("Align");
      fireEvent.click(getIconButton(result.container, "rotate-group-cw"));
      await pollBothOrientations(key, location.rotate("left", "clockwise"));
    });

    it("shows the first symbol's Show value and writes a new one to all", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          Schematic.Node.createConfig({
            variant: "tank",
            label: { hidden: key === "n2" },
          }),
      });
      await openTab("Label");
      expect(getSwitch("Show").checked).toBe(true);
      fireEvent.click(getSwitch("Show"));
      await expect
        .poll(async () =>
          [await retrieveConfig(key, "n1"), await retrieveConfig(key, "n2")].map(
            (c) => c.label,
          ),
        )
        .toMatchObject([{ hidden: true }, { hidden: true }]);
    });

    it("hides the label of a symbol but not the face of a button", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          Schematic.Node.createConfig({ variant: key === "n1" ? "button" : "tank" }),
      });
      await openTab("Label");
      fireEvent.click(getSwitch("Show"));
      await expect
        .poll(async () => (await retrieveConfig(key, "n2")).label)
        .toMatchObject({ hidden: true });
      expect((await retrieveConfig(key, "n1")).label).toMatchObject({ hidden: false });
    });

    it("has no Show for buttons alone", async () => {
      await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () => Schematic.Node.createConfig({ variant: "button" }),
      });
      await openTab("Label");
      await screen.findByText("Wrap width");
      expect(screen.queryByText("Show")).toBeNull();
    });

    describe("text", () => {
      const configsOf = async (key: string): Promise<Record<string, unknown>[]> => [
        await retrieveConfig(key, "n1"),
        await retrieveConfig(key, "n2"),
      ];
      const labelsOf = async (key: string): Promise<unknown[]> =>
        (await configsOf(key)).map((c) => c.label);

      it("sets the text style of every label but not of a button", async () => {
        const style = await createTextStyle();
        const { key } = await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: (key) =>
            Schematic.Node.createConfig({ variant: key === "n1" ? "button" : "tank" }),
        });
        const [button] = await labelsOf(key);
        await openTab("Label");
        await pickTextStyle("Label", style.name);
        await expect
          .poll(async () => await labelsOf(key))
          .toMatchObject([button, { textStyle: { type: "named", key: style.key } }]);
      });

      it.each([
        { reads: "on the page", key: "", shown: LIGHT.colors.text },
        { reads: "on the fill", key: uuid.create(), shown: LIGHT.colors.gray.l0 },
      ])("shows an Auto color for page references that reads $reads", async (page) => {
        await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: () =>
            Schematic.Node.createConfig({
              variant: "off_page_reference",
              page: { type: "schematic", key: page.key },
              fillColor: fixed(BLUE),
            }),
        });
        await openTab("Label");
        await screen.findByText("Wrap width");
        await waitFor(() =>
          expect(shownColor("Color")).toBe(color.cssString(page.shown)),
        );
      });

      it("shows the color that labels draw in while their color is Auto", async () => {
        await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: () => Schematic.Node.createConfig({ variant: "tank" }),
        });
        await openTab("Label");
        await screen.findByText("Wrap width");
        await waitFor(() =>
          expect(shownColor("Color")).toBe(color.cssString(LIGHT.colors.text)),
        );
      });

      it("shows no text style for buttons alone", async () => {
        await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: () => Schematic.Node.createConfig({ variant: "button" }),
        });
        await openTab("Label");
        await screen.findByText("Wrap width");
        expect(screen.queryByRole("button", { name: /^Style / })).toBeNull();
      });

      it("shows Mixed and changes only the size of each label", async () => {
        const { key } = await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: (key) =>
            Schematic.Node.createConfig({
              variant: "tank",
              label: { textStyle: key === "n1" ? SMALL : LARGE },
            }),
        });
        await openTab("Label");
        const dialog = await openTextStyle("Mixed");
        const size = within(dialog).getByRole<HTMLInputElement>("textbox", {
          name: "Size",
        });
        expect([size.value, size.placeholder]).toEqual(["", "Mixed"]);
        fireEvent.focus(size);
        fireEvent.change(size, { target: { value: "30" } });
        fireEvent.blur(size);
        await expect
          .poll(async () => await labelsOf(key))
          .toMatchObject([
            { textStyle: { type: "fixed", size: 30, weight: 400 } },
            { textStyle: { type: "fixed", size: 30, weight: 700 } },
          ]);
      });

      it("takes back a pick on several readouts in one undo step", async () => {
        const style = await createTextStyle();
        const { key } = await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: () => Schematic.Node.createConfig({ variant: "readout" }),
        });
        const before = await configsOf(key);
        await openTab("Style");
        await pickTextStyle("Readout", style.name);
        const textStyle = { type: "named", key: style.key };
        await expect
          .poll(async () => await configsOf(key))
          .toMatchObject([{ textStyle }, { textStyle }]);
        await act(async () => {
          await client.schematics.undo(key);
        });
        await expect.poll(async () => await configsOf(key)).toEqual(before);
      });

      it("keeps the color of a style on each item that takes its own size", async () => {
        const style = await createTextStyle({ color: fixed(GREEN) });
        const { key } = await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: (key) =>
            Schematic.Node.createConfig({
              variant: "readout",
              textStyle: { type: "named", key: style.key },
              textColor: key === "n1" ? fixed(BLUE) : undefined,
            }),
        });
        await openTab("Style");
        const dialog = await openTextStyle(style.name);
        fireEvent.click(within(dialog).getByText("Custom"));
        fireEvent.click(within(dialog).getByText("Normal"));
        const textStyle = { type: "fixed", size: 24, weight: 400 };
        await expect
          .poll(async () => await configsOf(key))
          .toMatchObject([
            { textStyle, textColor: fixed(BLUE) },
            { textStyle, textColor: fixed(GREEN) },
          ]);
      });

      it("shows one color for a text box, whose main color is its text", async () => {
        const style = await createTextStyle({ color: fixed(GREEN) });
        const { key } = await renderProperties({
          nodeKeys: ["n1", "n2"],
          createConfig: () =>
            Schematic.Node.createConfig({
              variant: "text_box",
              textStyle: { type: "named", key: style.key },
            }),
        });
        await openTab("Style");
        await screen.findByRole("button", { name: `Style ${style.name}` });
        await waitFor(() => expect(shownColor("Color")).toBe(GREEN));
        expect(screen.getAllByText("Color")).toHaveLength(1);
        setRoleColor("Color", RED);
        await expect
          .poll(async () => (await configsOf(key)).map((c) => fixedHexOf(c.textColor)))
          .toEqual([RED, RED]);
      });
    });

    it("applies label wrap width to every selected symbol", async () => {
      const { key, result } = await renderProperties({ nodeKeys: ["n1", "n2"] });
      await openTab("Label");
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
        createConfig: () => Schematic.Node.createConfig({ variant: "button" }),
      });
      await openTab("Label");
      expect(getInputByItemLabel(result.container, "Wrap width").value).toBe("150");
    });

    it("shows Mixed when the wrap widths differ", async () => {
      const { result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: (key) =>
          Schematic.Node.createConfig({
            variant: "tank",
            label: { maxInlineSize: key === "n1" ? 80 : 120 },
          }),
      });
      await openTab("Label");
      const input = getInputByItemLabel(result.container, "Wrap width");
      expect([input.value, input.placeholder]).toEqual(["", "Mixed"]);
    });

    it("keeps the wrap width of every selected symbol when cleared", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1", "n2"],
        createConfig: () =>
          Schematic.Node.createConfig({
            variant: "tank",
            label: { maxInlineSize: 80 },
          }),
      });
      await openTab("Label");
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
      const { key } = await renderProperties({ nodeKeys: ["n1", "n2"], onStatuses });
      await screen.findByText("Align");
      const panel = screen.getByRole("tabpanel", { name: "Arrange" });
      for (const icon of [
        "align-y-center",
        "align-x-center",
        "align-left",
        "align-top",
        "align-bottom",
        "align-right",
      ])
        fireEvent.click(getIconButton(panel, icon));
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
            (st) => st.variant === "error" && st.message === "Failed to space symbols",
          ),
        ).toBe(true),
      );
    });

    it("reports a layout error when a typed gap cannot be measured", async () => {
      const onStatuses = vi.fn();
      await renderProperties({ nodeKeys: ["n1", "n2", "n3"], onStatuses });
      const gap = await screen.findByLabelText("Gap across");
      fireEvent.change(gap, { target: { value: "40" } });
      fireEvent.blur(gap);
      await waitFor(() =>
        expect(onStatuses).toHaveBeenCalledWith(
          expect.arrayContaining([
            expect.objectContaining({
              variant: "error",
              message: "Failed to space symbols",
            }),
          ]),
        ),
      );
    });
  });

  // A pause longer than the window that joins edits must not split one drag in two.
  describe("paused drags", () => {
    const pause = async (): Promise<void> =>
      await act(async () => await sleep.sleep(TimeSpan.milliseconds(600)));
    // The form holds its last edit for 200 ms, and a person undoes after it sends.
    const undo = async (key: string): Promise<void> => {
      await pause();
      await act(async () => {
        await client.schematics.undo(key);
      });
    };

    it("takes back a paused drag on a number field in one undo step", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      const width = async (): Promise<number> =>
        schematic.tankNodeConfigZ.parse(await retrieveConfig(key, "n1")).dimensions
          .width;
      const start = await width();
      // Past the 15 px threshold, a dimension changes by a quarter of each pixel.
      const { move, release } = dragHandle(
        getInputByItemLabel(result.container, "Width"),
        15 + 40,
      );
      await expect.poll(width).toBe(start + 10);
      await pause();
      move(15 + 80);
      release();
      await expect.poll(width).toBe(start + 20);
      await undo(key);
      await expect.poll(width).toBe(start);
    });

    it("takes back a paused drag on the color picker in one undo step", async () => {
      const { key } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      const stroke = async (): Promise<string | undefined> =>
        fixedHexOf((await retrieveConfig(key, "n1")).strokeColor);
      const swatch = getHexInput("Stroke")
        .closest(".lyra-color-input")
        ?.querySelector<HTMLElement>(".lyra-color-swatch");
      assertDefined(swatch);
      // A fixed color opens the picker on its Custom tab.
      fireEvent.click(swatch);
      const plane = await screen.findByRole("slider", {
        name: "Saturation and brightness",
      });
      const b = plane.getBoundingClientRect();
      const at = (fx: number) => ({
        pointerId: 1,
        button: 0,
        isPrimary: true,
        clientX: b.left + fx * b.width,
        clientY: b.top + b.height / 2,
      });
      fireEvent.pointerDown(plane, at(0.2));
      fireEvent.pointerMove(plane, at(0.4));
      await expect.poll(stroke).not.toBe(RED);
      const paused = await stroke();
      await pause();
      fireEvent.pointerMove(plane, at(0.8));
      fireEvent.pointerUp(plane, at(0.8));
      await expect.poll(stroke).not.toBe(paused);
      await undo(key);
      await expect.poll(stroke).toBe(RED);
    });
  });

  describe("whole-number drags", () => {
    it("rounds a dimension drag to a whole number of pixels", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      const input = getInputByItemLabel(result.container, "Width");
      const start = Number(input.value);
      // Past the 15 px threshold, a dimension changes by a quarter of each pixel.
      const { release } = dragHandle(input, 15 + 43);
      await waitFor(() => expect(input.value).toBe(String(start + 11)));
      release();
      await expect
        .poll(
          async () =>
            schematic.tankNodeConfigZ.parse(await retrieveConfig(key, "n1")).dimensions
              .width,
        )
        .toBe(start + 11);
    });

    it("rounds a corner radius drag to a whole percent", async () => {
      const { key, result } = await renderProperties({
        nodeKeys: ["n1"],
        createConfig: createTankConfig,
      });
      await openTab("Style");
      const input = getInputByItemLabel(result.container, "Y border radius");
      const start = Number(input.value);
      // Past the 15 px threshold, the radius changes by a twentieth of each pixel.
      const { release } = dragHandle(input, 15 + 30);
      await waitFor(() => expect(input.value).toBe(String(start + 2)));
      release();
      await expect
        .poll(
          async () =>
            schematic.tankNodeConfigZ.parse(await retrieveConfig(key, "n1"))
              .borderRadius?.topLeft.y,
        )
        .toBe(start + 2);
    });
  });
});
