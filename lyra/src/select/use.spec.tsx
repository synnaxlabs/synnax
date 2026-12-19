// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { runtime } from "@synnaxlabs/x";
import { act, fireEvent, renderHook } from "@testing-library/react";
import { type PropsWithChildren, type ReactNode, useState } from "react";
import { describe, expect, it } from "vitest";

import { Select } from "@/select";
import { Shortcut } from "@/shortcut";

const DATA = ["1", "2", "3"];
const DATA_FN = () => DATA;

interface Harness<V> {
  value: V;
  onSelect: (key: string) => void;
  clear: () => void;
}

const renderFrame = <V,>(
  initial: V,
  frame: (value: V, onChange: (next: V) => void, children: ReactNode) => ReactNode,
) => {
  const state = { value: initial };
  const Wrapper = ({ children }: PropsWithChildren): ReactNode => {
    const [value, onChange] = useState<V>(initial);
    state.value = value;
    return <>{frame(value, onChange, children)}</>;
  };
  return renderHook(
    (): Harness<V> => {
      const { onSelect, clear } = Select.useContext<string>();
      return {
        get value() {
          return state.value;
        },
        onSelect,
        clear,
      };
    },
    { wrapper: Wrapper },
  );
};

const renderMultiple = (
  props: Partial<Select.UseMultipleProps<string>> = {},
  initial: string[] = [],
  getData: () => string[] = () => DATA,
  os?: runtime.OS,
) =>
  renderFrame(initial, (value, onChange, children) => (
    <Shortcut.Provider os={os}>
      <Select.Frame
        multiple
        data={getData()}
        value={value}
        onChange={onChange}
        {...props}
      >
        {children}
      </Select.Frame>
    </Shortcut.Provider>
  ));

interface SingleOptions {
  allowNone?: boolean;
  autoSelectOnNone?: boolean;
  closeDialogOnSelect?: boolean;
}

const renderSingle = (
  { allowNone = true, autoSelectOnNone, closeDialogOnSelect }: SingleOptions = {},
  initial: string | null | undefined = undefined,
  getData: () => string[] = () => DATA,
) =>
  renderFrame(initial, (value, onChange, children) =>
    allowNone ? (
      <Select.Frame
        data={getData()}
        value={value ?? undefined}
        onChange={onChange}
        allowNone
        autoSelectOnNone={autoSelectOnNone}
        closeDialogOnSelect={closeDialogOnSelect}
      >
        {children}
      </Select.Frame>
    ) : (
      <Select.Frame
        data={getData()}
        value={value as string}
        onChange={onChange}
        allowNone={false}
        autoSelectOnNone={autoSelectOnNone}
      >
        {children}
      </Select.Frame>
    ),
  );

describe("useSelect", () => {
  describe("multiple selection", () => {
    it("should select two items", () => {
      const { result } = renderMultiple();
      act(() => result.current.onSelect("1"));
      expect(result.current.value).toEqual(["1"]);
      act(() => result.current.onSelect("2"));
      expect(result.current.value).toEqual(["1", "2"]);
    });

    it("should deselect an item when you click it again", () => {
      const { result } = renderMultiple();
      act(() => result.current.onSelect("1"));
      act(() => result.current.onSelect("2"));
      act(() => result.current.onSelect("1"));
      expect(result.current.value).toEqual(["2"]);
    });

    it("should clear all selections", () => {
      const { result } = renderMultiple();
      act(() => result.current.onSelect("1"));
      act(() => result.current.onSelect("2"));
      act(() => result.current.clear());
      expect(result.current.value).toEqual([]);
    });
    describe("no not allow none", () => {
      it("should not allow removing the last selection", () => {
        const { result } = renderMultiple({ allowNone: false });
        act(() => result.current.onSelect("1"));
        act(() => result.current.onSelect("1"));
        expect(result.current.value).toEqual(["1"]);
      });

      it("should not clear the selection when clear() is called", () => {
        const { result } = renderMultiple({ allowNone: false });
        act(() => result.current.onSelect("1"));
        act(() => result.current.clear());
        expect(result.current.value).toEqual(["1"]);
      });
    });
    describe("replaceOnSingle", () => {
      it("should replace the selection when you click a new item", () => {
        const { result } = renderMultiple({ replaceOnSingle: true });
        act(() => result.current.onSelect("1"));
        act(() => result.current.onSelect("2"));
        expect(result.current.value).toEqual(["2"]);
      });
    });

    it.each([
      ["select the clicked item", {}],
      ["not replace", { replaceOnSingle: true }],
    ])("should %s on shift when the anchor left the order", (_, props) => {
      let data = ["1", "2", "3"];
      const { result, rerender } = renderMultiple(props, [], () => data);
      act(() => result.current.onSelect("1"));
      act(() => {
        data = ["2", "3", "4"];
        rerender();
      });
      fireEvent.keyDown(document.body, { key: "Shift", shiftKey: true });
      act(() => result.current.onSelect("3"));
      expect(result.current.value).toEqual(["1", "3"]);
    });

    describe("modifier clicks", () => {
      const click = (
        result: { current: Harness<string[]> },
        key: string,
        mods: { ctrlKey?: boolean; metaKey?: boolean },
      ) => {
        fireEvent.keyDown(document.body, { key: "Control", ...mods });
        act(() => result.current.onSelect(key));
      };

      it("should leave the selection alone on a Control click on macOS", () => {
        const { result } = renderMultiple(
          { replaceOnSingle: true },
          [],
          DATA_FN,
          "macOS",
        );
        act(() => result.current.onSelect("1"));
        click(result, "2", { ctrlKey: true });
        expect(result.current.value).toEqual(["1"]);
      });

      it("should toggle an item on a Command click on macOS", () => {
        const { result } = renderMultiple(
          { replaceOnSingle: true },
          [],
          DATA_FN,
          "macOS",
        );
        act(() => result.current.onSelect("1"));
        click(result, "2", { metaKey: true });
        expect(result.current.value).toEqual(["1", "2"]);
      });

      it("should toggle an item on a Control click off macOS", () => {
        const { result } = renderMultiple(
          { replaceOnSingle: true },
          [],
          DATA_FN,
          "Windows",
        );
        act(() => result.current.onSelect("1"));
        click(result, "2", { ctrlKey: true });
        expect(result.current.value).toEqual(["1", "2"]);
      });
    });

    it("should clear the selection when clear() is called", () => {
      const { result } = renderMultiple();
      act(() => result.current.onSelect("1"));
      act(() => result.current.clear());
      expect(result.current.value).toEqual([]);
    });

    describe("autoSelectOnNone", () => {
      it("should auto-select the first item when value is empty", () => {
        const { result } = renderMultiple({ autoSelectOnNone: true });
        expect(result.current.value).toEqual(["1"]);
      });

      it("should not auto-select when value is not empty", () => {
        const { result } = renderMultiple({ autoSelectOnNone: true }, ["2"]);
        expect(result.current.value).toEqual(["2"]);
      });

      it("should auto-select after clearing when autoSelectOnNone is true", () => {
        const { result } = renderMultiple({ autoSelectOnNone: true });
        expect(result.current.value).toEqual(["1"]);
        act(() => result.current.onSelect("2"));
        expect(result.current.value).toEqual(["1", "2"]);
        act(() => result.current.clear());
        expect(result.current.value).toEqual(["1"]);
      });

      it("should not auto-select when autoSelectOnNone is false", () => {
        const { result } = renderMultiple({ autoSelectOnNone: false });
        expect(result.current.value).toEqual([]);
      });

      it("should auto-select first item when allowNone is false and autoSelectOnNone is true", () => {
        const { result } = renderMultiple({ allowNone: false, autoSelectOnNone: true });
        expect(result.current.value).toEqual(["1"]);
      });

      it("should auto-select when the selected list item is removed", () => {
        let data = ["1", "2", "3"];
        const { result, rerender } = renderMultiple(
          { allowNone: false, autoSelectOnNone: true },
          [],
          () => data,
        );
        expect(result.current.value).toEqual(["1"]);
        act(() => {
          data = ["2", "3"];
          rerender();
        });
        expect(result.current.value).toEqual(["2"]);
      });

      it("should keep a selection made as its old item is removed", () => {
        let data = ["1", "2", "3"];
        const { result } = renderMultiple(
          { autoSelectOnNone: true, replaceOnSingle: true },
          ["1"],
          () => data,
        );
        act(() => {
          data = ["2", "3"];
          result.current.onSelect("3");
        });
        expect(result.current.value).toEqual(["3"]);
      });
    });
  });
  describe("single selection", () => {
    it("should select one item", () => {
      const { result } = renderSingle();
      act(() => result.current.onSelect("1"));
      expect(result.current.value).toEqual("1");
      act(() => result.current.onSelect("2"));
      expect(result.current.value).toEqual("2");
    });

    it("should deselect an item when you click it again", () => {
      const { result } = renderSingle();
      act(() => result.current.onSelect("1"));
      act(() => result.current.onSelect("1"));
      expect(result.current.value).toEqual(null);
    });

    it("should keep an item when you click it again in a closing dialog", () => {
      const { result } = renderSingle({ closeDialogOnSelect: true });
      act(() => result.current.onSelect("1"));
      act(() => result.current.onSelect("1"));
      expect(result.current.value).toEqual("1");
    });

    describe("not allow none", () => {
      it("should not allow clearing all selections", () => {
        const { result } = renderSingle({ allowNone: false });
        act(() => result.current.onSelect("1"));
        act(() => result.current.onSelect("1"));
        expect(result.current.value).toEqual("1");
      });
    });

    it("should clear the selection when clear() is called", () => {
      const { result } = renderSingle();
      act(() => result.current.onSelect("1"));
      act(() => result.current.clear());
      expect(result.current.value).toEqual(null);
    });

    describe("autoSelectOnNone", () => {
      it("should auto-select the first item when value is null", () => {
        const { result } = renderSingle({ autoSelectOnNone: true });
        expect(result.current.value).toEqual("1");
      });

      it("should not auto-select when value is not null", () => {
        const { result } = renderSingle({ autoSelectOnNone: true }, "2");
        expect(result.current.value).toEqual("2");
      });

      it("should auto-select after clearing when autoSelectOnNone is true and allowNone is true", () => {
        const { result } = renderSingle({ autoSelectOnNone: true, allowNone: true });
        expect(result.current.value).toEqual("1");
        act(() => result.current.onSelect("2"));
        expect(result.current.value).toEqual("2");
        act(() => result.current.clear());
        expect(result.current.value).toEqual("1");
      });

      it("should not auto-select when autoSelectOnNone is false", () => {
        const { result } = renderSingle({ autoSelectOnNone: false });
        expect(result.current.value).toEqual(undefined);
      });

      it("should auto-select first item when allowNone is false and autoSelectOnNone is true", () => {
        const { result } = renderSingle({ allowNone: false, autoSelectOnNone: true });
        expect(result.current.value).toEqual("1");
      });

      it("should handle empty data gracefully", () => {
        const { result } = renderSingle(
          { autoSelectOnNone: true },
          undefined,
          () => [],
        );
        expect(result.current.value).toEqual(undefined);
      });

      it("should auto-select when the selected list item is removed", () => {
        let data = ["1", "2", "3"];
        const { result, rerender } = renderSingle(
          { allowNone: false, autoSelectOnNone: true },
          undefined,
          () => data,
        );
        expect(result.current.value).toEqual("1");
        act(() => {
          data = ["2", "3"];
          rerender();
        });
        expect(result.current.value).toEqual("2");
      });
    });
  });
});

describe("opensMenu", () => {
  it("should report a Control click on macOS", () => {
    expect(Select.opensMenu({ ctrlKey: true }, "macOS")).toBe(true);
  });

  it.each([undefined, "Windows", "Linux"] as const)(
    "should not report a Control click on %s",
    (os) => expect(Select.opensMenu({ ctrlKey: true }, os)).toBe(false),
  );
});

describe("togglesKey", () => {
  it.each([
    ["macOS", { ctrlKey: false, metaKey: true }, true],
    ["macOS", { ctrlKey: true, metaKey: false }, false],
    ["Windows", { ctrlKey: true, metaKey: false }, true],
    [undefined, { ctrlKey: false, metaKey: true }, true],
    ["Linux", { ctrlKey: false, metaKey: false }, false],
  ] as const)("should read %s %o as %s", (os, mods, expected) => {
    expect(Select.togglesKey(mods, os)).toBe(expected);
  });
});

describe("hasModifier", () => {
  it.each([
    ["shift", { shiftKey: true, ctrlKey: false, metaKey: false }],
    ["control", { shiftKey: false, ctrlKey: true, metaKey: false }],
    ["command", { shiftKey: false, ctrlKey: false, metaKey: true }],
  ])("should report a %s click as a selection gesture", (_, e) => {
    expect(Select.hasModifier(e)).toBe(true);
  });

  it("should report an unmodified click as an activation", () => {
    expect(
      Select.hasModifier({ shiftKey: false, ctrlKey: false, metaKey: false }),
    ).toBe(false);
  });
});
