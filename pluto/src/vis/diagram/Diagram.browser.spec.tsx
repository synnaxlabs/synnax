// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/diagram/Diagram.css";
import "@xyflow/react/dist/base.css";

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location, scheduler, TimeSpan } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render as renderBare,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  type NodeProps,
  SmoothStepEdge,
  useReactFlow,
  useReactFlowStoreApi,
  type Viewport as RFViewport,
} from "@xyflow/react";
import {
  type CSSProperties,
  type ReactElement,
  type ReactNode,
  type Ref,
  useState,
} from "react";
import { afterAll, describe, expect, it, onTestFinished, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { CSS } from "@/css";
import { createControl, TestProvider } from "@/telem/control/parts/testutil";
import { render } from "@/testutil";
import { Viewport } from "@/viewport";
import { Diagram } from "@/vis/diagram";
import { diagram } from "@/vis/diagram/aether";
import { BINDINGS } from "@/vis/diagram/testutil";
import { View } from "@/vis/diagram/view";
import { Legend } from "@/vis/legend";

// The nodrag child stands in for a connection handle: React Flow's drag filter rejects
// it, so its mousedown reaches the window like a click on the canvas would.
const NodeView = ({ id }: NodeProps): ReactElement => (
  <div>
    {id}
    <span className={`nodrag ${Diagram.ZOOM_CLASS}`} data-testid={`handle-${id}`} />
  </div>
);

const NODE_TYPES = { custom: NodeView };
const EDGE_TYPES = { default: SmoothStepEdge };

const NODES: Diagram.Node[] = [
  { key: "a", position: { x: 0, y: 0 } },
  { key: "b", position: { x: 200, y: 0 } },
];
const noop = () => {};

interface HarnessProps {
  children?: ReactNode;
  themeKey?: string;
  onSelectionChange: (selected: string[]) => void;
  onViewportChange: (viewport: RFViewport) => void;
  editable?: boolean;
  onPaste?: () => void;
  onCopy?: () => void;
  onCut?: () => void;
  onDelete?: (keys: string[]) => void;
  viewportMode?: Viewport.Mode;
  snap?: Diagram.snap.State;
  onSnapChange?: (state: Diagram.snap.State) => void;
  onMove?: (moves: Diagram.Move[]) => void;
  diagramRef?: Ref<HTMLDivElement>;
  visible?: boolean;
}

interface ViewProbeProps {
  onChange: (viewport: RFViewport) => void;
}

// Reports each view of the diagram. It subscribes after the diagram, so the diagram has
// taken a view when the probe reports it.
const ViewProbe = ({ onChange }: ViewProbeProps): null => {
  View.useOnChange(onChange);
  return null;
};

// The diagram fills its parent, so the parent gives it a size.
const SIZE: CSSProperties = { width: 1000, height: 500 };

// The diagram is controlled, so the harness feeds each selection back as the next
// `selected` prop the way a caller would.
const Harness = ({
  themeKey = "synnaxLight",
  onSelectionChange,
  onViewportChange,
  children,
  editable = true,
  onPaste,
  onCopy,
  onCut,
  onDelete = noop,
  viewportMode = "zoom",
  snap: initialSnap = { disabled: true, mode: "partner" },
  onSnapChange,
  onMove = noop,
  diagramRef,
  visible = true,
}: HarnessProps): ReactElement => {
  const [selected, setSelected] = useState<string[]>([]);
  const [snap, setSnap] = useState(initialSnap);
  const handleSnapChange = (next: Diagram.snap.State): void => {
    setSnap(next);
    onSnapChange?.(next);
  };
  const handleSelectionChange = (next: string[]): void => {
    setSelected(next);
    onSelectionChange(next);
  };
  return (
    <Theming.Provider theme={{ key: themeKey }} applyCSSVars={false}>
      <Shortcut.Provider bindings={BINDINGS} os="macOS">
        <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
          <div style={SIZE}>
            <Diagram.Provider>
              <Diagram.Diagram
                nodeTypes={NODE_TYPES}
                edgeTypes={EDGE_TYPES}
                ref={diagramRef}
                nodes={NODES}
                edges={[]}
                onMove={onMove}
                onConnect={noop}
                selected={selected}
                onSelectionChange={handleSelectionChange}
                editable={editable}
                onEditableChange={noop}
                onPaste={onPaste}
                onCopy={onCopy}
                onCut={onCut}
                onDelete={onDelete}
                viewportMode={viewportMode}
                onViewportModeChange={noop}
                gestures={Viewport.DEFAULT_GESTURES[viewportMode]}
                dragHandle=".pluto-drag-handle"
                pointedNode={() => null}
                isJunction={() => false}
                snap={snap}
                onSnapChange={handleSnapChange}
                visible={visible}
              >
                {children}
              </Diagram.Diagram>
              <ViewProbe onChange={onViewportChange} />
            </Diagram.Provider>
          </div>
        </Tooltip.Config>
      </Shortcut.Provider>
    </Theming.Provider>
  );
};

type Overrides = Pick<HarnessProps, "editable" | "visible">;

const renderDiagram = async (
  children?: ReactNode,
  props: Pick<
    HarnessProps,
    | "editable"
    | "onPaste"
    | "onCopy"
    | "onCut"
    | "onDelete"
    | "themeKey"
    | "viewportMode"
    | "snap"
    | "onSnapChange"
    | "onMove"
    | "diagramRef"
  > = {},
  registry: aether.ComponentRegistry = {},
) => {
  const onSelectionChange = vi.fn<(selected: string[]) => void>();
  const onViewportChange = vi.fn<(viewport: RFViewport) => void>();
  const harness = (overrides: Overrides = {}): ReactElement => (
    <Harness
      onSelectionChange={onSelectionChange}
      onViewportChange={onViewportChange}
      {...props}
      {...overrides}
    >
      {children}
    </Harness>
  );
  const result = render(harness(), {
    registry: { ...diagram.REGISTRY, ...registry },
    render: true,
  });
  await waitFor(() => expect(node("b")).not.toBeNull());
  const rerender = (overrides: Overrides): void => result.rerender(harness(overrides));
  return { onSelectionChange, onViewportChange, rerender };
};

const node = (key: string): HTMLElement =>
  document.querySelector(`.react-flow__node[data-id="${key}"]`) as HTMLElement;

const handle = (key: string): HTMLElement =>
  document.querySelector(`[data-testid="handle-${key}"]`) as HTMLElement;

const pane = (): HTMLElement =>
  document.querySelector(".react-flow__pane") as HTMLElement;

const flowRoot = (): HTMLElement =>
  document.querySelector(".react-flow") as HTMLElement;

const container = (): HTMLElement =>
  document.querySelector(".pluto-diagram__container") as HTMLElement;

// Each button moves the view away from the fit to its zoom, so a fit or a reset has
// something to change.
const ZOOMS = {
  Pan: 0.5,
  "Zoom between stops": 1.03,
  "Zoom in far": 4,
  "Zoom out far": 0.25,
};

const Pan = (): ReactElement => {
  const { setViewport } = useReactFlow();
  return (
    <>
      {Object.entries(ZOOMS).map(([name, zoom]) => (
        <button key={name} onClick={() => void setViewport({ x: 40, y: 40, zoom })}>
          {name}
        </button>
      ))}
    </>
  );
};

const Slide = (): ReactElement => {
  const { getViewport, setViewport } = useReactFlow();
  const slide = (): void => {
    const { x, y, zoom } = getViewport();
    void setViewport({ x: x + 40, y, zoom });
  };
  return <button onClick={slide}>Slide</button>;
};

// The diagram fits its view once React Flow measures the nodes.
const waitForFit = async (
  onViewportChange: ReturnType<typeof vi.fn<(viewport: RFViewport) => void>>,
): Promise<void> =>
  await waitFor(() =>
    expect(onViewportChange).toHaveBeenCalledWith(
      expect.not.objectContaining({ x: 0, y: 0 }),
    ),
  );

const pressKeys = (code: string, init: KeyboardEventInit = {}): void => {
  fireEvent.keyDown(document.activeElement ?? document.body, { code, ...init });
  fireEvent.keyUp(document.activeElement ?? document.body, { code, ...init });
};

describe("Diagram", () => {
  afterAll(() => vi.unstubAllGlobals());

  describe("controls", () => {
    it("names the fit view button for assistive technology", async () => {
      await renderDiagram(<Diagram.Controls.FitView />);
      expect(
        screen.getByRole("button", { name: "Fit view to contents" }),
      ).toBeDefined();
    });

    it.each([
      { name: "button", role: "button", item: <Diagram.Controls.ToggleEdit /> },
      { name: "menu item", role: "menuitem", item: <Diagram.Menu.ToggleEditItem /> },
    ])(
      "should say on the edit $name how to edit while the view holds control",
      async ({ role, item }) => {
        const control = createControl();
        await renderDiagram(
          <TestProvider>{item}</TestProvider>,
          { editable: false },
          control.registry,
        );
        const getEdit = () => screen.getByRole(role, { name: "Enable editing" });
        expect(getEdit()).not.toHaveAttribute("aria-disabled");
        expect(getEdit()).not.toHaveAccessibleDescription();
        await control.setStatus("acquired");
        await waitFor(() => expect(getEdit()).toHaveAttribute("aria-disabled", "true"));
        // The tooltip is closed, and a screen reader still gets the reason.
        expect(screen.queryByRole("tooltip")).toBeNull();
        expect(getEdit()).toHaveAccessibleDescription("Release control to edit");
        fireEvent.pointerOver(getEdit(), { pointerType: "mouse" });
        expect((await screen.findByRole("tooltip")).textContent).toBe(
          "Release control to edit",
        );
      },
    );

    it("should show the zoom level and keep its menu open after a pick", async () => {
      const { onViewportChange } = await renderDiagram(<Diagram.Controls.Zoom />);
      await waitForFit(onViewportChange);
      const trigger = screen.getByRole("button", { name: "Zoom" });
      await waitFor(() => expect(trigger.textContent).toBe("100%"));
      fireEvent.click(trigger);
      fireEvent.click(await screen.findByText("Zoom in"));
      await waitFor(() => expect(trigger.textContent).toBe("110%"));
      expect(screen.getByText("Zoom out")).toBeDefined();
    });

    it("should pick a snap mode and hide the mode button while snapping is off", async () => {
      const onSnapChange = vi.fn<(state: Diagram.snap.State) => void>();
      await renderDiagram(
        <>
          <Diagram.Controls.SnapMode />
          <Diagram.Controls.ToggleSnap />
        </>,
        { snap: { disabled: false, mode: "partner" }, onSnapChange },
      );
      fireEvent.click(screen.getByRole("button", { name: "Snap mode" }));
      fireEvent.click(await screen.findByText("Box"));
      expect(onSnapChange).toHaveBeenLastCalledWith({ disabled: false, mode: "box" });
      await waitFor(() => expect(screen.queryByText("Handles")).toBeNull());
      fireEvent.click(screen.getByRole("button", { name: "Snap" }));
      expect(onSnapChange).toHaveBeenLastCalledWith({ disabled: true, mode: "box" });
      expect(screen.queryByRole("button", { name: "Snap mode" })).toBeNull();
    });

    it.each([
      { mode: "pan", button: 0, keys: 1 },
      { mode: "pan", button: 1, keys: 2 },
      { mode: "select", button: 0, keys: 2 },
      { mode: "select", button: 1, keys: 1 },
    ] as const)(
      "hints the gesture that pans or selects in $mode mode (button $button)",
      async ({ mode, button, keys }) => {
        await renderDiagram(<Diagram.Controls.SelectViewportMode />, {
          viewportMode: mode,
        });
        const buttons = document.querySelectorAll(".lyra-select-btns button");
        fireEvent.pointerEnter(buttons[button]);
        await waitFor(() => {
          const tip = document.querySelector(".lyra-tooltip");
          if (tip == null) throw new Error("tooltip did not open");
          expect(tip.querySelectorAll(".lyra-shortcut__keys > *")).toHaveLength(keys);
        });
      },
    );
  });

  describe("selection", () => {
    it("replaces the selection on a plain click", async () => {
      const { onSelectionChange } = await renderDiagram();
      fireEvent.click(node("a"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a"]);
      fireEvent.click(node("b"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b"]);
    });

    it("toggles the clicked node in the selection while Shift is held", async () => {
      const { onSelectionChange } = await renderDiagram();
      fireEvent.click(node("a"));
      fireEvent.keyDown(window, { key: "Shift", code: "ShiftLeft" });
      fireEvent.click(node("b"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a", "b"]);
      fireEvent.click(node("a"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["b"]);
      fireEvent.keyUp(window, { key: "Shift", code: "ShiftLeft" });
      fireEvent.click(node("a"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["a"]);
    });

    // Command inverts snapping during a drag, so it does not toggle the selection.
    it.each(["Meta", "Control"])(
      "replaces the selection on a click while %s is held",
      async (key) => {
        const { onSelectionChange } = await renderDiagram();
        fireEvent.click(node("a"));
        fireEvent.keyDown(window, { key, code: `${key}Left` });
        fireEvent.click(node("b"));
        expect(onSelectionChange).toHaveBeenLastCalledWith(["b"]);
        fireEvent.keyUp(window, { key, code: `${key}Left` });
      },
    );
  });

  describe("delete", () => {
    it.each(["Delete", "Backspace"])(
      "reports a %s as one change and drops it from the selection",
      async (key) => {
        const onDelete = vi.fn<(keys: string[]) => void>();
        const { onSelectionChange } = await renderDiagram(undefined, { onDelete });
        fireEvent.click(node("a"));
        container().focus();
        fireEvent.keyDown(container(), { key, code: key });
        await waitFor(() => expect(onDelete).toHaveBeenCalledWith(["a"]));
        expect(onSelectionChange).toHaveBeenLastCalledWith([]);
      },
    );

    it("leaves the selection alone while the focus is outside the diagram", async () => {
      const onDelete = vi.fn<(keys: string[]) => void>();
      await renderDiagram(undefined, { onDelete });
      fireEvent.click(node("a"));
      (document.activeElement as HTMLElement | null)?.blur();
      expect(
        fireEvent.keyDown(document.body, { key: "Backspace", code: "Backspace" }),
      ).toBe(true);
      await act(async () => {});
      expect(onDelete).not.toHaveBeenCalled();
    });

    it("deletes nothing in view mode", async () => {
      const onDelete = vi.fn<(keys: string[]) => void>();
      await renderDiagram(undefined, { onDelete, editable: false });
      fireEvent.click(node("a"));
      container().focus();
      fireEvent.keyDown(container(), { key: "Delete", code: "Delete" });
      await act(async () => {});
      expect(onDelete).not.toHaveBeenCalled();
    });
  });

  describe("color mode", () => {
    const preferDark = (dark: boolean): void => {
      vi.stubGlobal("matchMedia", (query: string): Partial<MediaQueryList> => ({
        matches: dark && query === "(prefers-color-scheme: dark)",
        addEventListener: noop,
        removeEventListener: noop,
      }));
    };

    it("follows a light theme when the OS prefers dark", async () => {
      preferDark(true);
      await renderDiagram(undefined, { themeKey: "synnaxLight" });
      expect(flowRoot().classList.contains("light")).toBe(true);
      expect(flowRoot().classList.contains("dark")).toBe(false);
    });

    it("follows a dark theme when the OS prefers light", async () => {
      preferDark(false);
      await renderDiagram(undefined, { themeKey: "synnaxDark" });
      expect(flowRoot().classList.contains("dark")).toBe(true);
      expect(flowRoot().classList.contains("light")).toBe(false);
    });
  });

  describe("zoom", () => {
    const zoomOf = (
      onViewportChange: ReturnType<typeof vi.fn<(viewport: RFViewport) => void>>,
    ): number | undefined => onViewportChange.mock.lastCall?.[0].zoom;

    const renderFocused = async (children?: ReactNode) => {
      const { onViewportChange } = await renderDiagram(
        <>
          <Pan />
          {children}
        </>,
      );
      await waitForFit(onViewportChange);
      container().focus();
      return onViewportChange;
    };

    // The key each code types, without Shift and with it, on a US keyboard.
    const TYPED: Record<string, [string, string]> = {
      Equal: ["=", "+"],
      Minus: ["-", "_"],
    };

    const pressCommand = (code: string, shift = false): void =>
      pressKeys(code, {
        key: TYPED[code][shift ? 1 : 0],
        metaKey: true,
        shiftKey: shift,
      });

    it.each([
      { from: undefined, shift: false, code: "Equal", to: 1.1 },
      { from: undefined, shift: false, code: "Minus", to: 0.9 },
      { from: undefined, shift: true, code: "Equal", to: 1.1 },
      { from: undefined, shift: true, code: "Minus", to: 0.9 },
      { from: "Zoom between stops", shift: false, code: "Equal", to: 1.1 },
      { from: "Zoom between stops", shift: false, code: "Minus", to: 1 },
      { from: "Pan", shift: false, code: "Minus", to: 0.33 },
    ] as const)(
      "should step from $from to the zoom stop $to on Command+$code (Shift: $shift)",
      async ({ from, shift, code, to }) => {
        const onViewportChange = await renderFocused();
        expect(zoomOf(onViewportChange)).toBe(1);
        if (from != null) {
          fireEvent.click(screen.getByRole("button", { name: from }));
          await waitFor(() => expect(zoomOf(onViewportChange)).toBe(ZOOMS[from]));
          container().focus();
        }
        pressCommand(code, shift);
        await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(to));
      },
    );

    // The second press steps from where the first one goes, so it shows that the first
    // one stayed at the limit.
    it.each([
      { from: "Zoom in far", first: "Equal", next: "Minus", to: 3 },
      { from: "Zoom out far", first: "Minus", next: "Equal", to: 0.33 },
    ] as const)(
      "should hold the zoom at $from on Command+$first",
      async ({ from, first, next, to }) => {
        const onViewportChange = await renderFocused();
        fireEvent.click(screen.getByRole("button", { name: from }));
        await waitFor(() => expect(zoomOf(onViewportChange)).toBe(ZOOMS[from]));
        container().focus();
        pressCommand(first);
        pressCommand(next);
        await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(to));
      },
    );

    it("should step once for each press while a step animates", async () => {
      const onViewportChange = await renderFocused();
      pressCommand("Equal");
      pressCommand("Equal");
      await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(1.25));
    });

    // The press and two repeats step three stops.
    it.each([
      { code: "Equal", key: "=", to: 1.5 },
      { code: "Minus", key: "-", to: 0.75 },
    ])(
      "should step on each repeat of a held Command+$code",
      async ({ code, key, to }) => {
        const onViewportChange = await renderFocused();
        const press = { key, code, metaKey: true };
        fireEvent.keyDown(container(), press);
        fireEvent.keyDown(container(), { ...press, repeat: true });
        fireEvent.keyDown(container(), { ...press, repeat: true });
        fireEvent.keyUp(container(), press);
        await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(to));
      },
    );

    // macOS sends no key up for = while Cmd is held.
    it("should step once for each press when the key up is lost", async () => {
      const onViewportChange = await renderFocused();
      fireEvent.keyDown(container(), { key: "=", code: "Equal", metaKey: true });
      fireEvent.keyDown(container(), { key: "=", code: "Equal", metaKey: true });
      await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(1.25));
    });

    it("should step from the current zoom once another change stops a step", async () => {
      const onViewportChange = await renderFocused();
      pressCommand("Equal");
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(0.5));
      container().focus();
      pressCommand("Equal");
      await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(0.67));
    });

    it("should step on from a menu pick when a key press follows it", async () => {
      const onViewportChange = await renderFocused(<Diagram.Controls.Zoom />);
      fireEvent.click(screen.getByRole("button", { name: "Zoom" }));
      fireEvent.click(await screen.findByText("Zoom in"));
      // The focus leaving the menu closes it.
      act(() => container().focus());
      pressCommand("Equal");
      await waitFor(() => expect(zoomOf(onViewportChange)).toBeCloseTo(1.25));
    });

    it("should fit at no more than 100% on Shift+1", async () => {
      const onViewportChange = await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(4));
      container().focus();
      pressKeys("Digit1", { key: "!", shiftKey: true });
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(1));
    });

    it("should zoom to the selection at no more than 200% on Shift+2", async () => {
      const onViewportChange = await renderFocused();
      fireEvent.click(node("a"));
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(0.5));
      container().focus();
      pressKeys("Digit2", { key: "@", shiftKey: true });
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(2));
    });

    it("should fit at no more than 100% on Shift+2 with nothing selected", async () => {
      const onViewportChange = await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(0.5));
      container().focus();
      pressKeys("Digit2", { key: "@", shiftKey: true });
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(1));
    });

    it("should zoom to 100% on Shift+0", async () => {
      const onViewportChange = await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(4));
      container().focus();
      pressKeys("Digit0", { key: ")", shiftKey: true });
      await waitFor(() => expect(zoomOf(onViewportChange)).toBe(1));
    });

    it.each([false, true])(
      "should keep the browser from zooming the page while the diagram has the focus (Shift: %s)",
      async (shiftKey) => {
        await renderFocused();
        fireEvent.keyDown(container(), { code: "MetaLeft", metaKey: true });
        if (shiftKey)
          fireEvent.keyDown(container(), {
            code: "ShiftLeft",
            metaKey: true,
            shiftKey,
          });
        const event = new KeyboardEvent("keydown", {
          code: "Equal",
          key: shiftKey ? "+" : "=",
          metaKey: true,
          shiftKey,
          bubbles: true,
          cancelable: true,
        });
        container().dispatchEvent(event);
        expect(event.defaultPrevented).toBe(true);
      },
    );

    // macOS sends no key up for Equal while Cmd is held, and a Cmd held when the window
    // gets the focus sends no key down.
    it.each([
      { name: "after Cmd+Equal", earlier: true },
      { name: "when Cmd went down before the focus", earlier: false },
    ])("should keep the browser from zooming the page $name", async ({ earlier }) => {
      await renderFocused();
      if (earlier) {
        fireEvent.keyDown(container(), { code: "MetaLeft", metaKey: true });
        fireEvent.keyDown(container(), { code: "Equal", metaKey: true });
      }
      const event = new KeyboardEvent("keydown", {
        code: "Minus",
        key: "-",
        metaKey: true,
        bubbles: true,
        cancelable: true,
      });
      container().dispatchEvent(event);
      expect(event.defaultPrevented).toBe(true);
    });

    const handleScale = (el: Element): string =>
      getComputedStyle(el).getPropertyValue("--pluto-diagram-handle-scale");

    it("should keep handles their size on screen up to 100% and grow them above it", async () => {
      await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("2"));
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("0.5"));
    });

    it("should give a live part each step of a zoom and the rest the last one", async () => {
      const onViewportChange = await renderFocused(
        <div data-testid="live" className={Diagram.LIVE_ZOOM_CLASS} />,
      );
      const live = screen.getByTestId("live");
      const steps: string[][] = [];
      onViewportChange.mockImplementation(() =>
        steps.push([handleScale(live), handleScale(handle("a"))]),
      );
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("0.5"));
      expect(steps).toEqual([
        ["2", "1"],
        ["0.5", "1"],
      ]);
      expect(handleScale(live)).toBe("0.5");
    });

    it("should mark the root as magnified while the zoom is above 100%", async () => {
      const magnified = CSS.BM("diagram", "magnified");
      const onViewportChange = await renderFocused(<Diagram.Controls.FitView />);
      expect(flowRoot().classList).not.toContain(magnified);
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      expect(onViewportChange.mock.lastCall?.[0].zoom).toBe(4);
      await waitFor(() => expect(flowRoot().classList).toContain(magnified));
      fireEvent.click(screen.getByRole("button", { name: "Fit view to contents" }));
      await waitFor(() => expect(flowRoot().classList).not.toContain(magnified));
    });

    it("should write no zoom on the root, whose style every part inherits", async () => {
      await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("0.5"));
      expect(handleScale(flowRoot())).toBe("");
    });

    it("should give a part that mounts later the zoom", async () => {
      await renderFocused();
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("0.5"));
      const late = document.createElement("div");
      late.innerHTML = `<i class="${Diagram.ZOOM_CLASS}"></i>`;
      flowRoot().append(late);
      const [inside] = late.children;
      await waitFor(() => expect(handleScale(inside)).toBe("0.5"));
      late.remove();
    });

    it("should give every part the zoom of a fit at once", async () => {
      const onViewportChange = await renderFocused(<Diagram.Controls.FitView />);
      fireEvent.click(screen.getByRole("button", { name: "Zoom in far" }));
      await waitFor(() => expect(handleScale(handle("a"))).toBe("0.5"));
      const steps: string[] = [];
      onViewportChange.mockImplementation(() => steps.push(handleScale(handle("a"))));
      fireEvent.click(screen.getByRole("button", { name: "Fit view to contents" }));
      await waitFor(() => expect(steps).toEqual(["1"]));
    });

    it("should write no zoom on a pan", async () => {
      const onViewportChange = await renderFocused(
        <>
          <Slide />
          <div data-testid="live" className={Diagram.LIVE_ZOOM_CLASS} />
        </>,
      );
      const live = screen.getByTestId("live");
      await waitFor(() => expect(handleScale(live)).not.toBe(""));
      const onWrite = vi.fn();
      const styles = new MutationObserver(onWrite);
      onTestFinished(() => styles.disconnect());
      for (const el of [flowRoot(), live])
        styles.observe(el, { attributeFilter: ["style"] });
      onViewportChange.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "Slide" }));
      await waitFor(() => expect(onViewportChange).toHaveBeenCalledOnce());
      expect(onWrite).not.toHaveBeenCalled();
    });
  });

  describe("snap", () => {
    // A resize from the top and a moved line end move a node this way.
    const MoveNode = (): ReactElement => {
      const { optionsStore } = useReactFlowStoreApi();
      const move = (): void =>
        optionsStore
          .getState()
          .emitNodeChanges([{ type: "position", id: "a", position: { x: -20, y: 7 } }]);
      return <button onClick={move}>Move a</button>;
    };

    it("should leave a move that is not a drag or an arrow key in place", async () => {
      const onMove = vi.fn<(moves: Diagram.Move[]) => void>();
      await renderDiagram(<MoveNode />, {
        snap: { disabled: false, mode: "box" },
        onMove,
      });
      fireEvent.click(screen.getByRole("button", { name: "Move a" }));
      expect(onMove).toHaveBeenLastCalledWith([
        { key: "a", position: { x: -20, y: 7 } },
      ]);
    });

    const SNAP: Diagram.snap.State = { disabled: false, mode: "partner" };
    const pressToggleSnap = (): void => pressKeys("Quote", { key: "'", metaKey: true });

    it("should turn snapping off on Command+'", async () => {
      const onSnapChange = vi.fn<(state: Diagram.snap.State) => void>();
      await renderDiagram(undefined, { snap: SNAP, onSnapChange });
      pressToggleSnap();
      expect(onSnapChange).toHaveBeenCalledExactlyOnceWith({ ...SNAP, disabled: true });
    });

    it("should leave snapping alone in view mode", async () => {
      const onSnapChange = vi.fn<(state: Diagram.snap.State) => void>();
      await renderDiagram(undefined, { snap: SNAP, onSnapChange, editable: false });
      pressToggleSnap();
      await act(async () => {});
      expect(onSnapChange).not.toHaveBeenCalled();
    });
  });

  describe("background", () => {
    it.each([false, true])(
      "should leave the grid to the canvas, with no SVG over it, while snap off = %s",
      async (disabled) => {
        const { onViewportChange } = await renderDiagram(<Diagram.Background />, {
          snap: { disabled, mode: "box" },
        });
        await waitForFit(onViewportChange);
        expect(document.querySelector(".react-flow__background")).toBeNull();
      },
    );
  });

  describe("resize", () => {
    const isInView = (key: string): boolean => {
      const view = container().getBoundingClientRect();
      const { left, right } = node(key).getBoundingClientRect();
      return left >= view.left && right <= view.right;
    };

    const resize = (size: Pick<CSSProperties, "width" | "height">): void => {
      const parent = container().parentElement;
      if (parent == null) throw new Error("the diagram has no parent");
      Object.assign(parent.style, size);
    };

    // Resizes the diagram and runs the debounce of the resize to its end. The observer
    // here starts last, so it reports after the observers of the diagram.
    const resizeAndSettle = async (
      size: Pick<CSSProperties, "width" | "height"> = { width: "120px" },
    ): Promise<void> => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      onTestFinished(() => void vi.useRealTimers());
      await act(async () => {
        resize(size);
        await new Promise<void>((resolve) => {
          const observer = new ResizeObserver(() => {
            observer.disconnect();
            resolve();
          });
          observer.observe(container());
        });
      });
      await act(async () => void vi.runAllTimers());
    };

    // The diagram renders again when it opens, some frames after it mounts. Wait for it
    // before waitForFrames, which does not run in act.
    const waitForOpened = async (): Promise<void> =>
      await waitFor(() =>
        expect(flowRoot().classList).toContain(CSS.BM("diagram", "opened")),
      );

    // A pan moves the view on each animation frame.
    const waitForFrames = async (count: number): Promise<void> => {
      for (let i = 0; i < count; i++) await scheduler.nextFrame();
    };

    const PanToEdge = (): ReactElement => {
      const { setViewport } = useReactFlow();
      return (
        <button onClick={() => void setViewport({ x: 5, y: 40, zoom: 1 })}>
          Pan to edge
        </button>
      );
    };

    it("should keep the box that lays out the nodes when the pane changes height", async () => {
      const { onViewportChange } = await renderDiagram();
      await waitForFit(onViewportChange);
      const viewport = flowRoot().querySelector<HTMLElement>(".react-flow__viewport");
      if (viewport == null) throw new Error("the diagram has no viewport");
      const height = viewport.offsetHeight;
      await resizeAndSettle({ height: "300px" });
      expect(container().offsetHeight).toBe(300);
      expect(viewport.offsetHeight).toBe(height);
    });

    it("should fit again in view mode while the view is still a fit", async () => {
      const { onViewportChange } = await renderDiagram(undefined, { editable: false });
      await waitForFit(onViewportChange);
      onViewportChange.mockClear();
      await resizeAndSettle();
      expect(onViewportChange).toHaveBeenCalled();
      expect(isInView("a")).toBe(true);
      expect(isInView("b")).toBe(true);
    });

    it("should keep a view that a person set", async () => {
      const { onViewportChange } = await renderDiagram(<Pan />, { editable: false });
      await waitForFit(onViewportChange);
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() =>
        expect(onViewportChange).toHaveBeenLastCalledWith(
          expect.objectContaining({ zoom: ZOOMS.Pan }),
        ),
      );
      onViewportChange.mockClear();
      await resizeAndSettle();
      expect(onViewportChange).not.toHaveBeenCalled();
    });

    it.each([true, false])(
      "should fit again each time it shows (editable: %s)",
      async (editable) => {
        const { onViewportChange, rerender } = await renderDiagram(<Pan />, {
          editable,
        });
        await waitForFit(onViewportChange);
        const fitted = onViewportChange.mock.lastCall?.[0];
        fireEvent.click(screen.getByRole("button", { name: "Pan" }));
        await waitFor(() =>
          expect(onViewportChange).toHaveBeenLastCalledWith(
            expect.objectContaining({ zoom: ZOOMS.Pan }),
          ),
        );
        rerender({ editable, visible: false });
        await waitFor(() => expect(node("b")).toBeNull());
        rerender({ editable, visible: true });
        await waitFor(() => expect(onViewportChange).toHaveBeenLastCalledWith(fitted));
      },
    );

    it("should fit again after the fit button ends a view that a person set", async () => {
      const { onViewportChange } = await renderDiagram(
        <>
          <Pan />
          <Diagram.Controls.FitView />
        </>,
        { editable: false },
      );
      await waitForFit(onViewportChange);
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      fireEvent.click(screen.getByRole("button", { name: "Fit view to contents" }));
      await resizeAndSettle();
      expect(isInView("a")).toBe(true);
      expect(isInView("b")).toBe(true);
    });

    it("should keep the view in edit mode until editing ends", async () => {
      const { onViewportChange, rerender } = await renderDiagram();
      await waitForFit(onViewportChange);
      onViewportChange.mockClear();
      await resizeAndSettle();
      expect(onViewportChange).not.toHaveBeenCalled();
      rerender({ editable: false });
      expect(onViewportChange).toHaveBeenCalled();
      expect(isInView("a")).toBe(true);
      expect(isInView("b")).toBe(true);
    });

    it("should keep the view in edit mode after the fit button", async () => {
      const { onViewportChange } = await renderDiagram(<Diagram.Controls.FitView />);
      await waitForFit(onViewportChange);
      fireEvent.click(screen.getByRole("button", { name: "Fit view to contents" }));
      onViewportChange.mockClear();
      await resizeAndSettle();
      expect(onViewportChange).not.toHaveBeenCalled();
    });

    it("should pan to a selection that the new size hides, at the same zoom", async () => {
      const { onViewportChange, rerender } = await renderDiagram();
      await waitForFit(onViewportChange);
      fireEvent.click(node("b"));
      onViewportChange.mockClear();
      await resizeAndSettle({ width: "300px" });
      vi.useRealTimers();
      await waitFor(() => expect(isInView("b")).toBe(true));
      const zooms = onViewportChange.mock.calls.map(([{ zoom }]) => zoom);
      expect(zooms.length).toBeGreaterThan(0);
      for (const zoom of zooms) expect(zoom).toBeCloseTo(1, 6);
      // The pan is not a view that the person set, so the fit runs when editing ends.
      rerender({ editable: false });
      await waitFor(() => expect(isInView("a")).toBe(true));
      expect(isInView("b")).toBe(true);
    });

    it("should keep the view when the selection stays in it", async () => {
      const { onViewportChange } = await renderDiagram();
      await waitForFit(onViewportChange);
      await waitForOpened();
      fireEvent.click(node("b"));
      onViewportChange.mockClear();
      await resizeAndSettle({ width: "900px" });
      await waitForFrames(5);
      expect(onViewportChange).not.toHaveBeenCalled();
    });

    it("should pan to a selection that a lower height hides", async () => {
      const { onViewportChange } = await renderDiagram();
      await waitForFit(onViewportChange);
      fireEvent.click(node("b"));
      await resizeAndSettle({ height: "120px" });
      vi.useRealTimers();
      await waitFor(() => {
        const { bottom } = node("b").getBoundingClientRect();
        expect(bottom).toBeLessThanOrEqual(container().getBoundingClientRect().bottom);
      });
    });

    it("should pan to a hidden selection after a resize in view mode", async () => {
      const { onViewportChange, rerender } = await renderDiagram();
      await waitForFit(onViewportChange);
      await resizeAndSettle({ width: "300px" });
      rerender({ editable: false });
      await resizeAndSettle({ width: "1000px" });
      rerender({ editable: true });
      fireEvent.click(node("b"));
      await resizeAndSettle({ width: "300px" });
      vi.useRealTimers();
      await waitFor(() => expect(isInView("b")).toBe(true));
    });

    it("should keep the view when a selection near the edge stays in it", async () => {
      const { onViewportChange } = await renderDiagram(<PanToEdge />);
      await waitForFit(onViewportChange);
      await waitForOpened();
      fireEvent.click(screen.getByRole("button", { name: "Pan to edge" }));
      fireEvent.click(node("a"));
      await waitFor(() => expect(node("a").classList).toContain("selected"));
      expect(isInView("a")).toBe(true);
      onViewportChange.mockClear();
      await resizeAndSettle({ width: "900px" });
      await waitForFrames(5);
      expect(onViewportChange).not.toHaveBeenCalled();
    });

    it("should fit when editing ends after a resize that interrupts a pan", async () => {
      const { onViewportChange, rerender } = await renderDiagram();
      await waitForFit(onViewportChange);
      await waitForOpened();
      fireEvent.click(node("b"));
      await resizeAndSettle({ width: "500px" });
      await waitForFrames(3);
      await resizeAndSettle({ width: "250px" });
      vi.useRealTimers();
      await waitFor(() => {
        const { right } = container().getBoundingClientRect();
        expect(right - node("b").getBoundingClientRect().right).toBeCloseTo(24, 3);
      });
      rerender({ editable: false });
      await waitFor(() => expect(isInView("a")).toBe(true));
      expect(isInView("b")).toBe(true);
    });

    it("should pan from the view that a person set during a pan", async () => {
      const { onViewportChange } = await renderDiagram(<PanToEdge />);
      await waitForFit(onViewportChange);
      await waitForOpened();
      fireEvent.click(node("b"));
      await resizeAndSettle({ width: "500px" });
      await waitForFrames(3);
      fireEvent.click(screen.getByRole("button", { name: "Pan to edge" }));
      await resizeAndSettle({ width: "200px" });
      vi.useRealTimers();
      await waitFor(() => {
        const { right } = container().getBoundingClientRect();
        expect(right - node("b").getBoundingClientRect().right).toBeCloseTo(24, 3);
      });
      expect(onViewportChange.mock.lastCall?.[0].y).toBe(40);
    });

    it("should keep the view when editing ends at the size of the fit", async () => {
      const { onViewportChange, rerender } = await renderDiagram();
      await waitForFit(onViewportChange);
      onViewportChange.mockClear();
      rerender({ editable: false });
      expect(onViewportChange).not.toHaveBeenCalled();
    });
  });

  describe("zoom reset", () => {
    // The spec waits for the fit, then pans away from it.
    const panAway = async (): Promise<
      ReturnType<typeof vi.fn<(viewport: RFViewport) => void>>
    > => {
      const { onViewportChange } = await renderDiagram(<Pan />);
      await waitForFit(onViewportChange);
      onViewportChange.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() => expect(onViewportChange).toHaveBeenCalled());
      onViewportChange.mockClear();
      return onViewportChange;
    };

    it("resets the view on a Control-click of the canvas", async () => {
      const onViewportChange = await panAway();
      fireEvent.pointerDown(pane(), { button: 0, ctrlKey: true });
      await waitFor(() => expect(onViewportChange).toHaveBeenCalled());
    });

    it("leaves the view alone on a Control-click of a node", async () => {
      const onViewportChange = await panAway();
      fireEvent.pointerDown(handle("a"), { button: 0, ctrlKey: true });
      await act(async () => {});
      expect(onViewportChange).not.toHaveBeenCalled();
    });
  });

  describe("clipboard", () => {
    it("does not paste while the diagram is not editable", async () => {
      const onPaste = vi.fn();
      await renderDiagram(undefined, { editable: false, onPaste });
      fireEvent.paste(document.querySelector(".pluto-diagram__container") as Element);
      expect(onPaste).not.toHaveBeenCalled();
    });

    it("leaves a paste in a text field of a child to the field", async () => {
      const onPaste = vi.fn();
      await renderDiagram(<input aria-label="Search" />, { onPaste });
      fireEvent.paste(screen.getByRole("textbox", { name: "Search" }));
      expect(onPaste).not.toHaveBeenCalled();
    });

    it("leaves a copy and a cut in a text field of a child to the field", async () => {
      const onCopy = vi.fn();
      const onCut = vi.fn();
      await renderDiagram(<input aria-label="Search" />, { onCopy, onCut });
      const field = screen.getByRole("textbox", { name: "Search" });
      fireEvent.copy(field);
      fireEvent.cut(field);
      expect(onCopy).not.toHaveBeenCalled();
      expect(onCut).not.toHaveBeenCalled();
      const container = document.querySelector(".pluto-diagram__container") as Element;
      fireEvent.copy(container);
      fireEvent.cut(container);
      expect(onCopy).toHaveBeenCalledTimes(1);
      expect(onCut).toHaveBeenCalledTimes(1);
    });
  });

  it("should attach its ref once, however often it renders", async () => {
    const diagramRef = vi.fn();
    const { onSelectionChange } = await renderDiagram(undefined, { diagramRef });
    for (const key of ["a", "b", "a", "b"]) {
      fireEvent.click(node(key));
      expect(onSelectionChange).toHaveBeenLastCalledWith([key]);
      expect(node(key).classList).toContain("selected");
    }
    expect(diagramRef).toHaveBeenCalledExactlyOnceWith(container());
  });

  describe("Overlay", () => {
    const PLACE: CSSProperties = { position: "absolute", top: 100, left: 100 };

    // The canvas passes presses through, so this stand-in for it takes them, and the
    // element at a point is then the one that paints on top.
    const coverWithText = (): void => {
      const text = document.createElement("div");
      Object.assign(text.style, { position: "fixed", inset: "0", zIndex: "2" });
      document.body.appendChild(text);
      onTestFinished(() => text.remove());
    };

    const topAt = (el: HTMLElement): Element | null => {
      const { left, top, width, height } = el.getBoundingClientRect();
      return document.elementFromPoint(left + width / 2, top + height / 2);
    };

    it("should draw its children over the text of the canvas", async () => {
      await renderDiagram(
        <>
          <button style={{ ...PLACE, zIndex: 20 }}>In the diagram</button>
          <Diagram.Overlay>
            <button style={{ ...PLACE, left: 300 }}>In the overlay</button>
          </Diagram.Overlay>
        </>,
      );
      coverWithText();
      const inDiagram = screen.getByText("In the diagram");
      const inOverlay = screen.getByText("In the overlay");
      expect(topAt(inDiagram)).not.toBe(inDiagram);
      expect(topAt(inOverlay)).toBe(inOverlay);
    });

    it("should keep its children under a legend", async () => {
      await renderDiagram(
        <Diagram.Overlay>
          <button style={{ ...PLACE, zIndex: 20 }}>In the overlay</button>
        </Diagram.Overlay>,
      );
      const { left, top, width, height } = screen
        .getByText("In the overlay")
        .getBoundingClientRect();
      renderBare(
        <Legend.Container
          value={{
            x: left,
            y: top,
            root: location.TOP_LEFT,
            units: { x: "px", y: "px" },
          }}
          style={{ width, height }}
        >
          Legend
        </Legend.Container>,
      );
      expect(topAt(screen.getByText("In the overlay"))).toBe(
        screen.getByText("Legend"),
      );
    });

    it("should pass a press beside its children to the diagram", async () => {
      await renderDiagram(
        <Diagram.Overlay>
          <button style={PLACE}>In the overlay</button>
        </Diagram.Overlay>,
      );
      const { left, top, width } = screen
        .getByText("In the overlay")
        .getBoundingClientRect();
      const beside = document.elementFromPoint(left + width + 5, top);
      expect(beside?.closest(".react-flow")).toBe(flowRoot());
    });

    it("should give its children the context of the diagram", async () => {
      const { onViewportChange } = await renderDiagram(
        <Diagram.Overlay>
          <Pan />
        </Diagram.Overlay>,
      );
      await waitForFit(onViewportChange);
      onViewportChange.mockClear();
      fireEvent.click(screen.getByRole("button", { name: "Pan" }));
      await waitFor(() =>
        expect(onViewportChange).toHaveBeenCalledWith(
          expect.objectContaining({ zoom: ZOOMS.Pan }),
        ),
      );
    });
  });
});

const renderStyled = async (colorMode: "light" | "dark"): Promise<HTMLElement> => {
  const { container } = await renderThemed(
    <div className={CSS.BE("diagram", "container")}>
      <div className={CSS.cls("react-flow", colorMode, CSS.B("diagram"))} />
    </div>,
  );
  const diagram = container.querySelector<HTMLElement>(".react-flow");
  if (diagram == null) throw new Error("expected a diagram element");
  return diagram;
};

describe("Diagram style", () => {
  it.each(["light", "dark"] as const)(
    "should show the theme through the background in the %s color mode",
    async (colorMode) => {
      const diagram = await renderStyled(colorMode);
      expect(getComputedStyle(diagram).backgroundColor).toBe("rgba(0, 0, 0, 0)");
    },
  );
});
