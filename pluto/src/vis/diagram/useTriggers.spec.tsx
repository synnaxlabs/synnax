// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers } from "@synnaxlabs/lyra/triggers";
import { fireEvent, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Viewport } from "@/viewport";
import { Diagram } from "@/vis/diagram";

const noop = () => {};
const noopCursor = () => {};

const defaultProps: Diagram.UseTriggersProps = {
  onUndo: noop,
  onRedo: noop,
  onCopy: noopCursor,
  onPaste: noopCursor,
  onClearSelection: noop,
  onSelectAll: noop,
};

const wrapper = ({ children }: PropsWithChildren): ReactElement => (
  <Triggers.Provider>{children}</Triggers.Provider>
);

const renderTriggers = (props: Partial<Diagram.UseTriggersProps>): void => {
  renderHook(() => Diagram.useTriggers({ ...defaultProps, ...props }), { wrapper });
};

const press = (...codes: string[]): void => {
  codes.forEach((code) => fireEvent.keyDown(document.body, { code }));
  [...codes].reverse().forEach((code) => fireEvent.keyUp(document.body, { code }));
};

describe("Diagram.useTriggers", () => {
  it("should call onUndo when Control+Z is pressed", () => {
    const onUndo = vi.fn();
    renderTriggers({ onUndo });
    fireEvent.keyDown(document.body, { code: "ControlLeft" });
    fireEvent.keyDown(document.body, { code: "KeyZ", ctrlKey: true });
    expect(onUndo).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyZ" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
  });

  it("should call onRedo when Control+Shift+Z is pressed", () => {
    const onRedo = vi.fn();
    renderTriggers({ onRedo });
    fireEvent.keyDown(document.body, { code: "ShiftLeft", shiftKey: true });
    fireEvent.keyDown(document.body, { code: "ControlLeft", shiftKey: true });
    fireEvent.keyDown(document.body, {
      code: "KeyZ",
      ctrlKey: true,
      shiftKey: true,
    });
    expect(onRedo).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyZ" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
    fireEvent.keyUp(document.body, { code: "ShiftLeft" });
  });

  it("should call onCopy when Control+C is pressed", () => {
    const onCopy = vi.fn();
    renderTriggers({ onCopy });
    fireEvent.keyDown(document.body, { code: "ControlLeft" });
    fireEvent.keyDown(document.body, { code: "KeyC", ctrlKey: true });
    expect(onCopy).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyC" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
  });

  it("should call onPaste when Control+V is pressed", () => {
    const onPaste = vi.fn();
    renderTriggers({ onPaste });
    fireEvent.keyDown(document.body, { code: "ControlLeft" });
    fireEvent.keyDown(document.body, { code: "KeyV", ctrlKey: true });
    expect(onPaste).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyV" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
  });

  it("should call onGroup when Control+G is pressed", () => {
    const onGroup = vi.fn();
    renderTriggers({ onGroup });
    fireEvent.keyDown(document.body, { code: "ControlLeft" });
    fireEvent.keyDown(document.body, { code: "KeyG", ctrlKey: true });
    expect(onGroup).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyG" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
  });

  it("should call onUngroup and not onGroup when Control+Shift+G is pressed", () => {
    const onGroup = vi.fn();
    const onUngroup = vi.fn();
    renderTriggers({ onGroup, onUngroup });
    fireEvent.keyDown(document.body, { code: "ShiftLeft", shiftKey: true });
    fireEvent.keyDown(document.body, { code: "ControlLeft", shiftKey: true });
    fireEvent.keyDown(document.body, { code: "KeyG", ctrlKey: true, shiftKey: true });
    expect(onUngroup).toHaveBeenCalledOnce();
    expect(onGroup).not.toHaveBeenCalled();
    fireEvent.keyUp(document.body, { code: "KeyG" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
    fireEvent.keyUp(document.body, { code: "ShiftLeft" });
  });

  // Outside a diagram, the focus is never on it.
  it("should call neither onSelectKind nor onSelectAll on Control+Alt+A without the focus", () => {
    const onSelectAll = vi.fn();
    const onSelectKind = vi.fn();
    renderTriggers({ onSelectAll, onSelectKind });
    fireEvent.keyDown(document.body, { code: "AltLeft", altKey: true });
    fireEvent.keyDown(document.body, { code: "ControlLeft", altKey: true });
    fireEvent.keyDown(document.body, { code: "KeyA", ctrlKey: true, altKey: true });
    expect(onSelectKind).not.toHaveBeenCalled();
    expect(onSelectAll).not.toHaveBeenCalled();
    fireEvent.keyUp(document.body, { code: "KeyA" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
    fireEvent.keyUp(document.body, { code: "AltLeft" });
  });

  it("should call onClear when Escape is pressed", () => {
    const onClearSelection = vi.fn();
    renderTriggers({ onClearSelection });
    fireEvent.keyDown(document.body, { code: "Escape" });
    expect(onClearSelection).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "Escape" });
  });

  it("should call onSelectAll when Control+A is pressed", () => {
    const onSelectAll = vi.fn();
    renderTriggers({ onSelectAll });
    fireEvent.keyDown(document.body, { code: "ControlLeft" });
    fireEvent.keyDown(document.body, { code: "KeyA", ctrlKey: true });
    expect(onSelectAll).toHaveBeenCalledOnce();
    fireEvent.keyUp(document.body, { code: "KeyA" });
    fireEvent.keyUp(document.body, { code: "ControlLeft" });
  });

  describe("read-only diagrams", () => {
    it("should withhold the shortcuts that change the diagram", () => {
      const onUndo = vi.fn();
      const onRedo = vi.fn();
      const onPaste = vi.fn();
      const onGroup = vi.fn();
      const onUngroup = vi.fn();
      renderTriggers({ onUndo, onRedo, onPaste, onGroup, onUngroup, editable: false });
      // The context menu already withholds undo and redo from a viewer. The keyboard
      // route has to agree, or a read-only diagram rewrites itself on Control+Z.
      press("ControlLeft", "KeyZ");
      press("ControlLeft", "ShiftLeft", "KeyZ");
      press("ControlLeft", "KeyV");
      press("ControlLeft", "KeyG");
      press("ControlLeft", "ShiftLeft", "KeyG");
      expect(onUndo).not.toHaveBeenCalled();
      expect(onRedo).not.toHaveBeenCalled();
      expect(onPaste).not.toHaveBeenCalled();
      expect(onGroup).not.toHaveBeenCalled();
      expect(onUngroup).not.toHaveBeenCalled();
    });

    it("should keep a read-only diagram navigable", () => {
      const onCopy = vi.fn();
      const onSelectAll = vi.fn();
      const onClearSelection = vi.fn();
      renderTriggers({ onCopy, onSelectAll, onClearSelection, editable: false });
      // Copying and selecting read the diagram rather than write it, so they survive
      // the read-only gate.
      press("ControlLeft", "KeyC");
      press("ControlLeft", "KeyA");
      press("Escape");
      expect(onCopy).toHaveBeenCalledOnce();
      expect(onSelectAll).toHaveBeenCalledOnce();
      expect(onClearSelection).toHaveBeenCalledOnce();
    });
  });

  // Renders the hook inside a diagram context, which holds the focus and the snap.
  const renderInDiagram = (
    props: Partial<Diagram.UseTriggersProps>,
    context: Partial<Diagram.ContextValue>,
  ): void => {
    const value: Diagram.ContextValue = {
      editable: true,
      visible: true,
      onEditableChange: noop,
      viewportMode: "select",
      onViewportModeChange: noop,
      triggers: Viewport.DEFAULT_TRIGGERS.select,
      fitViewOnResize: false,
      setFitViewOnResize: noop,
      fitViewOptions: {},
      hasFocus: () => false,
      hoveredNode: () => null,
      zoom: noop,
      onSnapChange: noop,
      ...context,
    };
    const DiagramWrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Triggers.Provider>
        <Diagram.Context value={value}>{children}</Diagram.Context>
      </Triggers.Provider>
    );
    renderHook(() => Diagram.useTriggers({ ...defaultProps, ...props }), {
      wrapper: DiagramWrapper,
    });
  };

  describe("duplicate", () => {
    const focused = { hasFocus: () => true };

    it("should call onDuplicate on Control+D while the diagram has the focus", () => {
      const onDuplicate = vi.fn();
      renderInDiagram({ onDuplicate }, focused);
      press("ControlLeft", "KeyD");
      expect(onDuplicate).toHaveBeenCalledOnce();
    });

    it("should not call onDuplicate without the focus", () => {
      const onDuplicate = vi.fn();
      renderInDiagram({ onDuplicate }, {});
      press("ControlLeft", "KeyD");
      expect(onDuplicate).not.toHaveBeenCalled();
    });

    it("should not call onDuplicate on a read-only diagram", () => {
      const onDuplicate = vi.fn();
      renderInDiagram({ onDuplicate, editable: false }, focused);
      press("ControlLeft", "KeyD");
      expect(onDuplicate).not.toHaveBeenCalled();
    });

    // A browser bookmarks the page on Control+D.
    const pressDuplicate = (): boolean => {
      fireEvent.keyDown(document.body, { code: "ControlLeft", ctrlKey: true });
      return !fireEvent.keyDown(document.body, { code: "KeyD", ctrlKey: true });
    };

    it("should keep the browser from acting on Control+D when it duplicates", () => {
      renderInDiagram({ onDuplicate: vi.fn() }, focused);
      expect(pressDuplicate()).toBe(true);
    });

    it.each([
      { name: "a read-only diagram", props: { editable: false }, context: focused },
      { name: "no focus", props: {}, context: {} },
    ])("should leave Control+D to the browser with $name", ({ props, context }) => {
      renderInDiagram({ onDuplicate: vi.fn(), ...props }, context);
      expect(pressDuplicate()).toBe(false);
    });

    it("should leave Control+D to the browser without a duplicate handler", () => {
      renderInDiagram({}, focused);
      expect(pressDuplicate()).toBe(false);
    });
  });

  describe("menu keys", () => {
    const focused = { hasFocus: () => true };

    // Returns whether the browser default of each event ran.
    const pressShiftF10 = (): boolean[] => {
      const init = { code: "F10", shiftKey: true };
      fireEvent.keyDown(document.body, { code: "ShiftLeft", shiftKey: true });
      const prevented = [
        !fireEvent.keyDown(document.body, init),
        !fireEvent.keyUp(document.body, init),
      ];
      fireEvent.keyUp(document.body, { code: "ShiftLeft" });
      return prevented;
    };

    it("should open the menu on a press of Shift+F10 and keep the browser out", () => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey }, focused);
      fireEvent.keyDown(document.body, { code: "ShiftLeft", shiftKey: true });
      expect(!fireEvent.keyDown(document.body, { code: "F10", shiftKey: true })).toBe(
        true,
      );
      expect(onMenuKey).toHaveBeenCalledOnce();
    });

    it("should open the menu on a release of the Menu key and keep the browser out", () => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey }, focused);
      expect(!fireEvent.keyDown(document.body, { code: "ContextMenu" })).toBe(true);
      expect(onMenuKey).not.toHaveBeenCalled();
      expect(!fireEvent.keyUp(document.body, { code: "ContextMenu" })).toBe(true);
      expect(onMenuKey).toHaveBeenCalledOnce();
    });

    it("should open the menu again on a quick second press of Shift+F10", () => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey }, focused);
      pressShiftF10();
      pressShiftF10();
      expect(onMenuKey).toHaveBeenCalledTimes(2);
    });

    // The Console turns the other keys off in view mode.
    it.each([
      { name: "a read-only diagram", props: { editable: false } },
      { name: "the other keys turned off", props: { enabled: false } },
    ])("should open the menu on $name", ({ props }) => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey, ...props }, focused);
      pressShiftF10();
      expect(onMenuKey).toHaveBeenCalledOnce();
    });

    it("should leave the menu keys to the browser without the focus", () => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey }, {});
      expect(pressShiftF10()).toEqual([false, false]);
      expect(onMenuKey).not.toHaveBeenCalled();
    });

    it("should leave the menu keys to the browser without a menu", () => {
      renderInDiagram({}, focused);
      expect(pressShiftF10()).toEqual([false, false]);
    });

    it("should not open the menu on Control+Shift+F10", () => {
      const onMenuKey = vi.fn();
      renderInDiagram({ onMenuKey }, focused);
      press("ControlLeft", "ShiftLeft", "F10");
      expect(onMenuKey).not.toHaveBeenCalled();
    });
  });

  describe("snap", () => {
    const SNAP: Diagram.snap.State = { disabled: false, mode: "partner" };

    const renderSnap = (props: Partial<Diagram.UseTriggersProps>) => {
      const onSnapChange = vi.fn<(state: Diagram.snap.State) => void>();
      renderInDiagram(props, { snap: SNAP, onSnapChange });
      return onSnapChange;
    };

    it("should turn snapping off on Control+Quote", () => {
      const onSnapChange = renderSnap({});
      press("ControlLeft", "Quote");
      expect(onSnapChange).toHaveBeenCalledExactlyOnceWith({ ...SNAP, disabled: true });
    });

    it("should leave snapping alone on a read-only diagram", () => {
      const onSnapChange = renderSnap({ editable: false });
      press("ControlLeft", "Quote");
      expect(onSnapChange).not.toHaveBeenCalled();
    });
  });
});
