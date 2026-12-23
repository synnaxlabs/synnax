// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  type group,
  project,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { Haul } from "@synnaxlabs/lyra/haul";
import {
  Canvas,
  Panel as PlutoPanel,
  Schematic as PSchematic,
} from "@synnaxlabs/pluto";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import { color, id, type runtime } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ComponentType, PropsWithChildren, ReactElement } from "react";
import { onTestFinished } from "vitest";
import * as z from "zod";

import { Project } from "@/feature/project";
import { Schematic } from "@/feature/schematic";
import { Command } from "@/platform/command";
import { Modals } from "@/platform/modals";
import { createResourceTab, primePanel } from "@/platform/panel/testutil";
import { Tree } from "@/platform/tree";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  renderEnsured,
} from "@/testutil";

export const client = createTestClient();

const TAB = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];

/** The lazily loaded toolbar of a schematic tab. */
export const TabToolbar = TAB.Toolbar;

/** The lazily loaded canvas of a schematic tab. */
export const TabContent = TAB.Content;

/**
 * Loads the lazy tab content and toolbar. Await it at the top level of a spec file, so
 * the cold load runs while the file imports, which no timeout bounds.
 */
export const preloadTab = async (): Promise<void> => {
  await Promise.all([TAB.Content.preload(), TAB.Toolbar.preload()]);
};

const stubStateZ = z.looseObject({});

// The real diagram worker needs a canvas, and the published ether entry does not export
// the control workers.
class DiagramStub extends aether.Composite<typeof stubStateZ> {
  static readonly TYPE = "Diagram";
  override schema = stubStateZ;
}

class ControllerStub extends aether.Composite<typeof stubStateZ> {
  static readonly TYPE = "Controller";
  override schema = stubStateZ;
}

class LegendStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "Legend";
  override schema = stubStateZ;
}

// Symbols draw through workers that the published ether entry does not export.
class SymbolNodeStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "SymbolNode";
  override schema = stubStateZ;
}

class ValueStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "value";
  override schema = stubStateZ;
}

class StringValueStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "StringValue";
  override schema = stubStateZ;
}

class BackdropStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "backdrop";
  override schema = stubStateZ;
}

class GridStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = "diagram-grid";
  override schema = stubStateZ;
}

class PointerStub extends aether.Leaf<typeof stubStateZ> {
  static readonly TYPE = canvas.Pointer.TYPE;
  override schema = stubStateZ;
}

/**
 * Stubs the Aether workers that a schematic on a visible canvas mounts, so its symbols
 * and lines render with no GPU.
 */
export const STUB_REGISTRY: aether.ComponentRegistry = {
  [DiagramStub.TYPE]: DiagramStub,
  [ControllerStub.TYPE]: ControllerStub,
  [LegendStub.TYPE]: LegendStub,
  [SymbolNodeStub.TYPE]: SymbolNodeStub,
  [ValueStub.TYPE]: ValueStub,
  [StringValueStub.TYPE]: StringValueStub,
  [BackdropStub.TYPE]: BackdropStub,
  [GridStub.TYPE]: GridStub,
};

/**
 * Mounts children inside the schematic of the tab in edit mode, with no toolbar and no
 * session wiring, so a render count sees only what the children read.
 */
export const SchematicBench = ({ children }: PropsWithChildren): ReactElement => {
  const { key } = PlutoPanel.useTabResource();
  return (
    <PSchematic.Suspended schematicKey={key}>
      <PSchematic.Schematic
        editable
        visible
        viewport={{ position: { x: 0, y: 0 }, zoom: 1 }}
        onViewportChange={() => {}}
        onEditableChange={() => {}}
        fitViewOnResize={false}
        setFitViewOnResize={() => {}}
        viewportMode="select"
        onViewportModeChange={() => {}}
      >
        {children}
      </PSchematic.Schematic>
    </PSchematic.Suspended>
  );
};

let projectKey: string | undefined;

/** Returns the key of the shared test project every created schematic lives under. */
export const testProjectKey = async (): Promise<string> =>
  (projectKey ??= (await client.projects.create({ name: id.create() })).key);

/** Creates a schematic on the test Core under a shared test project. */
export const createSchematic = async (
  overrides: Partial<schematic.New> = {},
): Promise<schematic.Schematic> =>
  await client.schematics.create({
    project: await testProjectKey(),
    name: uniqueName("schematic"),
    ...overrides,
  });

/**
 * Builds preloaded Session state that registers per-schematic UI state under key,
 * merged over the schematic zero state.
 */
export const createPreloadedState = (
  key: string,
  overrides: Partial<Session.Schematic.State> = {},
): ConsolePreloadedState => ({
  [Session.Schematic.SLICE_NAME]: {
    ...Session.Schematic.ZERO_SLICE_STATE,
    windows: {
      [MAIN_WINDOW]: { [key]: { ...Session.Schematic.ZERO_STATE, ...overrides } },
    },
  },
});

// A schematic measures itself from its canvas, and a spec has no canvas.
const BODY = { current: document.body };

/**
 * Mounts a stand-in for the text that the canvas draws over a diagram. The canvas
 * passes presses through, but the stand-in takes them, so the element at a point is the
 * one that paints on top.
 */
export const mountCanvasText = (): HTMLElement => {
  const text = document.createElement("div");
  Object.assign(text.style, { position: "fixed", inset: "0", zIndex: "2" });
  document.body.appendChild(text);
  onTestFinished(() => text.remove());
  return text;
};

export interface RenderSchematicOptions {
  schematic?: Partial<schematic.New>;
  sessionState?: Partial<Session.Schematic.State>;
  /** Extra Aether components merged over the default Console test registry. */
  additionalRegistry?: aether.ComponentRegistry;
  /** The client the component renders against; defaults to the root client. */
  as?: Client;
  /**
   * Selects the panel and its tab in the pointer scope of a canvas, so the diagram
   * renders its contents.
   */
  visible?: boolean;
  /** Keys bound beside the schematic's own commands, by command. */
  bindings?: Record<string, string[]>;
  /** The platform the keys show for. Defaults to the Console wrapper's. */
  os?: runtime.OS;
}

const BINDINGS = Command.createBindings([
  ...Schematic.COMMANDS,
  ...Vis.DIAGRAM_COMMANDS,
]);

/**
 * renderSchematic creates a schematic on the server, mounts Component inside the panel
 * and tab scopes of a seeded resource tab (the way the mosaic renders a tab) with the
 * schematic loaded into the Flux cache and its Session state preloaded, and returns the
 * render result plus the Redux store and schematic.
 */
export const renderSchematic = async (
  Component: ComponentType,
  {
    schematic: overrides,
    sessionState,
    additionalRegistry,
    as = client,
    visible = false,
    bindings,
    os,
  }: RenderSchematicOptions = {},
) => {
  const created = await createSchematic(overrides);
  const { wrapper: Wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: createPreloadedState(created.key, sessionState),
    additionalRegistry: { [PointerStub.TYPE]: PointerStub, ...additionalRegistry },
    bindings: { ...BINDINGS, ...bindings },
    os,
  });
  await renderEnsured(Wrapper, PSchematic.useEnsure, { key: created.key });
  const { panelKey, tabKey } = await createResourceTab(
    client,
    schematic.resourceID(created.key),
  );
  await primePanel(Wrapper, panelKey);
  if (visible) {
    store.dispatch(Session.Panel.select({ key: panelKey }));
    store.dispatch(
      Session.Panel.internalSelectTab({ key: panelKey, tabKey, otherTabKeys: [] }),
    );
  }
  // React counts a `use` read as a suspend even when it is cached. A sync act leaves
  // the work it queues unflushed.
  let result!: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          {visible ? (
            <Canvas.Pointer container={BODY}>
              <Component />
            </Canvas.Pointer>
          ) : (
            <Component />
          )}
          <Modals.Stack />
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key: created.key, schematic: created, result, store };
};

/**
 * renderSchematicTree creates a schematic on the server under a fresh project and
 * mounts the real tree rooted at that project with the schematic tree item registered,
 * plus a live modal stack. Returns the created schematic, its tree root, and the
 * backing Redux store.
 */
export const renderSchematicTree = async (overrides: Partial<schematic.New> = {}) => {
  const proj = await client.projects.create({ name: id.create() });
  const created = await client.schematics.create({
    project: proj.key,
    name: uniqueName("schematic"),
    ...overrides,
  });
  const rootID = project.resourceID(proj.key);
  const { wrapper: Console, store } = await createConsoleWrapper({ client });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Haul.Provider>{children}</Haul.Provider>
    </Console>
  );
  const items = { ...Project.TREE_ITEMS, ...Schematic.TREE_ITEMS };
  const result = render(
    <Tree.Provider items={items}>
      <Tree.Tree root={rootID} />
      <Modals.Stack />
    </Tree.Provider>,
    { wrapper: Wrapper },
  );
  return { schematic: created, rootID, result, store };
};

const getEditorPart = (className: string, what: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(`.${className}`);
  assertDefined(el, `no symbol editor ${what}`);
  return el;
};

/** Returns the inspector of the symbol editor. */
export const getInspector = (): HTMLElement =>
  getEditorPart("console-symbol-editor__inspector", "inspector");

/** Returns the state strip above the drawing of the symbol editor. */
export const getStateStrip = (): HTMLElement =>
  getEditorPart("console-symbol-editor__strip", "state strip");

/** Returns the open paint dialog of the symbol editor. */
export const getPaintDialog = (): HTMLElement =>
  getEditorPart("console-symbol-editor__paint-dialog", "paint dialog");

const escapeRegExp = (s: string): string => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// The name of a list or tree item of the symbol editor also holds the labels of its
// buttons and its detail, so a query matches the start of the name.
const nameStart = (name: string): RegExp => new RegExp(`^${escapeRegExp(name)}( |$)`);

/**
 * Returns the item of the symbol editor's part tree that shows name, at depth 1 for a
 * part or the whole drawing and at depth 2 for a shape of a part.
 */
export const getTreeItem = (name: string, depth = 1): HTMLElement => {
  const item = screen
    .getAllByRole("treeitem", { name: nameStart(name) })
    .find((el) => el.getAttribute("aria-level") === String(depth));
  assertDefined(item, `no tree item ${name} at depth ${depth}`);
  return item;
};

/** Returns the item that shows name in a list of the open tab of the symbol editor. */
export const getListItem = (name: string): HTMLElement =>
  within(screen.getByRole("tabpanel")).getByRole("option", { name: nameStart(name) });

/** Returns the list of the symbol editor that holds item. */
export const getListOf = (item: HTMLElement): HTMLElement => {
  const list = item.closest<HTMLElement>(".console-schematic__list");
  assertDefined(list, "the item is in no symbol editor list");
  return list;
};

/** Returns the header of the inspector section with the given title. */
export const getInspectorSection = (title: string): HTMLElement => {
  const header = within(getInspector()).getByRole("heading", {
    name: title,
  }).parentElement;
  assertDefined(header, `no inspector section ${title}`);
  return header;
};

/**
 * Returns the hex of the color that a paint button of the inspector shows, or undefined
 * when it shows an icon.
 */
export const getPaintHex = (label: string): string | undefined => {
  const swatch = within(getInspector())
    .getByRole("button", { name: label })
    .querySelector<HTMLElement>(".console-symbol-editor__swatch");
  return swatch == null
    ? undefined
    : color.hex(getComputedStyle(swatch).backgroundColor);
};

/** Reports whether the preview of the symbol editor marks shape as selected. */
export const isShapeMarked = (shape: Element): boolean =>
  shape.classList.contains("console-schematic__svg-region--selected");

/** Reports whether the preview of the symbol editor marks shape as hovered. */
export const isShapeHovered = (shape: Element): boolean =>
  shape.classList.contains("console-schematic__svg-region--hovered");

/** Returns the canvas of the rendered schematic, which takes the focus on a click. */
export const getCanvas = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".pluto-diagram__container");
  assertDefined(el, "no schematic canvas");
  return el;
};

/** Returns the node or line of the rendered schematic with the given key. */
export const getElement = (key: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(
    `.react-flow__node[data-id="${key}"], .react-flow__edge[data-id="${key}"]`,
  );
  assertDefined(el, `the schematic drew no element ${key}`);
  return el;
};

/** Returns the empty area of the rendered schematic, behind every node and line. */
export const getPane = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".react-flow__pane");
  assertDefined(el, "the schematic drew no pane");
  return el;
};

/** Reports whether the canvas controls keep control shown, as they do while its menu
 * is open. */
export const isControlPinned = (control: Element): boolean =>
  control.closest(`.${Vis.CONTROLS_PINNED_CLASS}`) != null;

/** An item of an open menu: its label, and whether it leads with an icon. */
export interface MenuItem {
  label: string;
  icon: boolean;
}

/**
 * Reads the open context menu, or the open submenu named title, as its groups: the
 * items between the dividers that show.
 */
export const readMenu = (title?: string): MenuItem[][] => {
  const surface =
    title == null
      ? document.querySelector<HTMLElement>(".lyra-menu-context")
      : screen.getByRole("dialog", { name: title, hidden: true });
  assertDefined(surface, "no open menu");
  const groups: MenuItem[][] = [[]];
  for (const child of Array.from(surface.children)) {
    if (child.classList.contains("lyra-menu__divider")) {
      if (getComputedStyle(child).display !== "none") groups.push([]);
      continue;
    }
    const item = child.matches('[role="menuitem"]')
      ? child
      : child.querySelector('[role="menuitem"]');
    if (item == null) continue;
    const label = item.cloneNode(true) as Element;
    label.querySelector('[aria-label="shortcut"]')?.remove();
    groups[groups.length - 1].push({
      label: (label.textContent ?? "").trim(),
      icon: item.querySelector(":scope > svg:first-child") != null,
    });
  }
  return groups;
};

/** Reads the labels of the open context menu or submenu, by group. */
export const readMenuLabels = (title?: string): string[][] =>
  readMenu(title).map((group) => group.map(({ label }) => label));

/** Returns the symbol-edit preview overlay handles with the given orientation. */
export const getOverlayHandles = (
  container: ParentNode,
  orientation: string,
): HTMLElement[] =>
  Array.from(
    container.querySelectorAll<HTMLElement>(`[data-orientation='${orientation}']`),
  );

/** Returns the symbol-edit preview wrapper that carries the pan and zoom transform. */
export const getPreviewTransformWrapper = (container: ParentNode): HTMLElement => {
  const el = container.querySelector<HTMLElement>(
    ".console-schematic-preview-svg-wrapper",
  );
  assertDefined(el, "preview transform wrapper not found");
  return el;
};

/** Returns the shape that selector picks in the drawing of the symbol-edit preview. */
export const getPreviewShape = <E extends Element = Element>(selector: string): E => {
  const shape = getPreviewTransformWrapper(document.body).querySelector<E>(selector);
  assertDefined(shape, `no shape ${selector} in the preview`);
  return shape;
};

/** Returns the boxes that pick the small shapes of the symbol-edit preview. */
export const getPreviewHitBoxes = (): HTMLElement[] =>
  Array.from(document.querySelectorAll<HTMLElement>(".console-symbol-editor__hit-box"));

/** The prompt text of the symbol-edit modal's initial SVG file-drop stage. */
export const SYMBOL_FILE_DROP_PROMPT =
  "Drop an SVG file here, or choose one from your computer.";

/** A minimal SVG whose single rect can act as a region selector target. */
const SYMBOL_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect id="body" width="10" height="10" fill="#ffffff"/></svg>';

/** Builds a valid symbol payload. */
export const createSymbolPayload = (name: string): schematic.symbol.New => ({
  name,
  data: {
    drawing: { type: "svg", markup: SYMBOL_SVG },
    handles: [],
    previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
  },
});

// A symbol file as main-era Consoles exported it: typeless camelCase symbolZ JSON
// carrying the persisted version field the schema stamped by default.
export const createLegacySymbolFile = (name: string): string =>
  JSON.stringify({
    version: 1,
    name,
    data: {
      svg: SYMBOL_SVG,
      variant: "static",
      states: [{ key: "base", name: "Base", regions: [] }],
      handles: [],
      previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
    },
  });

/** Returns the names of the symbols in the group on the test Core. */
export const symbolNames = async (key: group.Key): Promise<string[]> =>
  (await client.schematics.symbols.retrieve({ groups: [key] })).map((s) => s.name);

/**
 * Renders the toolbar of a new schematic that holds the nodes, keyed by node key, with
 * every node selected and the properties tab open. A node with no entry in names has no
 * name.
 */
export const renderSelected = async (
  configs: Record<string, schematic.NodeConfig>,
  names: Record<string, string> = {},
) => {
  const keys = Object.keys(configs);
  return await renderSchematic(TabToolbar, {
    schematic: {
      nodes: keys.map((key) => ({
        key,
        name: names[key],
        position: { x: 0, y: 0 },
        config: configs[key],
      })),
    },
    sessionState: {
      editable: true,
      selected: keys,
      toolbar: {
        selectedTab: "properties",
        selectedSymbolGroup: "general",
        symbolSet: "full",
        changing: false,
      },
    },
  });
};

/** Starts a symbol change, searches the symbols tab for the name, and picks it. */
export const pickSymbol = async (name: string): Promise<void> => {
  fireEvent.click(await screen.findByLabelText("Change symbol"));
  const symbols = await waitFor(() => {
    const el = document.querySelector<HTMLElement>(".console-schematic__symbols");
    assertDefined(el);
    return el;
  });
  fireEvent.change(screen.getByPlaceholderText("Search symbols"), {
    target: { value: name },
  });
  fireEvent.click(await within(symbols).findByText(name, { selector: "small" }));
};

/**
 * Finds the tab of the toolbar with the name in the toolbar's own tab bar, because the
 * symbols tab draws its groups as tabs too.
 */
export const findToolbarTab = async (name: string): Promise<HTMLElement> => {
  const bar = await waitFor(() => {
    const el = document.querySelector<HTMLElement>(
      ".console-schematic__toolbar-tab-selector",
    );
    assertDefined(el);
    return el;
  });
  return await within(bar).findByRole("tab", { name });
};

/** Creates a virtual channel on the test Core and returns its key. */
export const createChannel = async (): Promise<channel.Key> =>
  (
    await client.channels.create({
      name: uniqueName("channel"),
      dataType: DataType.UINT8,
      virtual: true,
    })
  ).key;

/** Creates a bound active state, which every clickable built-in has. */
export const createActiveBinding = async (): Promise<schematic.StateBinding> => {
  const [key, command] = await Promise.all([createChannel(), createChannel()]);
  return { key: "active", source: { type: "channel", key, command } };
};

/** Creates the config of a node that draws the built-in valve. */
export const createValveNode = (
  input: Partial<PSchematic.Node.Input<"symbol">> = {},
): schematic.NodeConfig =>
  PSchematic.Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
    ...input,
  });

/** Returns the node configs of the schematic on the test Core, by node key. */
export const retrieveConfigs = async (key: string) =>
  client.schematics.configsOf(await client.schematics.retrieve(key));

/** Returns the node and line names of the schematic on the test Core, by key. */
export const retrieveNames = async (key: string): Promise<Record<string, string>> =>
  Object.fromEntries(client.schematics.namesOf(await client.schematics.retrieve(key)));

/** Returns the layers panel of the rendered schematic, open or closed. */
export const getLayers = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".console-schematic-layers");
  assertDefined(el, "no layers panel");
  return el;
};

/** Returns the item of the layers panel with the given key, or null. */
export const queryLayer = (key: string): HTMLElement | null =>
  getLayers().querySelector<HTMLElement>(`[role="treeitem"][id="${key}"]`);

/** Returns the item of the layers panel with the given key. */
export const getLayer = (key: string): HTMLElement => {
  const item = queryLayer(key);
  assertDefined(item, `the layers panel lists no item ${key}`);
  return item;
};

/** Returns the caret that opens and closes the layers item with the given key. */
export const getLayerCaret = (key: string): HTMLElement => {
  const caret = getLayer(key).querySelector<HTMLElement>(
    ".lyra-tree__expansion-indicator",
  );
  assertDefined(caret, `the layers item ${key} has no caret`);
  return caret;
};

/** Returns the space of the layers panel that holds its items. */
export const getLayersBody = (): HTMLElement => {
  const el = getLayers().querySelector<HTMLElement>(".console-schematic-layers__body");
  assertDefined(el, "the layers panel is closed");
  return el;
};
