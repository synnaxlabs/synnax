// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, type Mock, vi } from "vitest";

import { Viewport } from "@/viewport";
import { Diagram } from "@/vis/diagram";
import { BINDINGS } from "@/vis/diagram/testutil";

const noop = (): void => {};

interface RenderProps extends Diagram.CommandsProps {
  focused?: boolean;
}

const renderCommands = ({ focused = false, ...props }: RenderProps): void => {
  const value: Diagram.ContextValue = {
    container: null,
    editable: true,
    visible: true,
    onEditableChange: noop,
    viewportMode: "select",
    onViewportModeChange: noop,
    gestures: Viewport.SELECT_GESTURES,
    fitViewOnResize: false,
    setFitViewOnResize: noop,
    fitViewOptions: {},
    hasFocus: () => focused,
    hoveredNode: () => null,
    zoom: noop,
    onSnapChange: noop,
    setResizePosition: noop,
  };
  render(
    <Shortcut.Provider bindings={BINDINGS} os="Windows">
      <Diagram.Context value={value}>
        <Diagram.Commands {...props} />
      </Diagram.Context>
    </Shortcut.Provider>,
  );
};

// Presses a key with Ctrl, the Mod key on Windows. Returns false when a command took
// it, since the provider then prevents its default.
const press = (key: string, init: KeyboardEventInit = {}): boolean =>
  fireEvent.keyDown(document.body, {
    key,
    code: key.length === 1 ? `Key${key.toUpperCase()}` : key,
    ctrlKey: true,
    ...init,
  });

describe("Diagram.Commands", () => {
  it.each([
    ["onSelectAll", "a", {}],
    ["onUndo", "z", {}],
    ["onRedo", "Z", { shiftKey: true }],
    ["onGroup", "g", {}],
    ["onUngroup", "G", { shiftKey: true }],
    ["onToggleLock", "L", { shiftKey: true }],
  ] as const)("should run %s on its keys", (prop, key, init) => {
    const handler = vi.fn();
    renderCommands({ [prop]: handler });
    expect(press(key, init)).toBe(false);
    expect(handler).toHaveBeenCalledOnce();
  });

  it("should run onUngroup and not onGroup on Mod+Shift+G", () => {
    const onGroup = vi.fn();
    const onUngroup = vi.fn();
    renderCommands({ onGroup, onUngroup });
    press("G", { shiftKey: true });
    expect(onUngroup).toHaveBeenCalledOnce();
    expect(onGroup).not.toHaveBeenCalled();
  });

  describe("clear selection", () => {
    it("should clear the selection on Escape", () => {
      const onClearSelection = vi.fn();
      renderCommands({ onClearSelection });
      expect(press("Escape", { ctrlKey: false })).toBe(false);
      expect(onClearSelection).toHaveBeenCalledOnce();
    });

    it("should leave Escape to the next area when nothing is selected", () => {
      renderCommands({});
      expect(press("Escape", { ctrlKey: false })).toBe(true);
    });
  });

  describe("focus", () => {
    const renderFocused = (focused: boolean): Record<string, Mock> => {
      const handlers = { onSelectKind: vi.fn(), onDuplicate: vi.fn() };
      renderCommands({ ...handlers, focused });
      return handlers;
    };

    it("should run select kind and duplicate while the diagram has the focus", () => {
      const { onSelectKind, onDuplicate } = renderFocused(true);
      expect(press("a", { altKey: true })).toBe(false);
      expect(press("d")).toBe(false);
      expect(onSelectKind).toHaveBeenCalledOnce();
      expect(onDuplicate).toHaveBeenCalledOnce();
    });

    it("should leave their keys to the page without the focus", () => {
      const { onSelectKind, onDuplicate } = renderFocused(false);
      expect(press("a", { altKey: true })).toBe(true);
      expect(press("d")).toBe(true);
      expect(onSelectKind).not.toHaveBeenCalled();
      expect(onDuplicate).not.toHaveBeenCalled();
    });
  });

  describe("view mode", () => {
    it("should provide no command and leave every key to the page", () => {
      const handlers = {
        onSelectAll: vi.fn(),
        onClearSelection: vi.fn(),
        onUndo: vi.fn(),
        onDuplicate: vi.fn(),
        onGroup: vi.fn(),
      };
      renderCommands({ ...handlers, editable: false, focused: true });
      expect(press("a")).toBe(true);
      expect(press("Escape", { ctrlKey: false })).toBe(true);
      expect(press("z")).toBe(true);
      expect(press("d")).toBe(true);
      expect(press("g")).toBe(true);
      Object.values(handlers).forEach((h) => expect(h).not.toHaveBeenCalled());
    });
  });
});
