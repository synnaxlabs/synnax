// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { act } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { TestProvider } from "@/schematic/control/testutil";
import { Menu as SchematicMenu } from "@/schematic/menu";
import { Control } from "@/telem/control";
import {
  click,
  createControl,
  type Held,
  SELF,
  type TestControl,
} from "@/telem/control/parts/testutil";
import { render } from "@/testutil";

const noop = (): void => {};
const CONTEXT: SchematicMenu.ContextValue = {
  editable: false,
  target: "symbol",
  keys: ["valve"],
  pointed: null,
  node: null,
  select: noop,
  selectAll: noop,
  selectKind: noop,
  cut: noop,
  copy: noop,
  paste: noop,
  duplicate: noop,
  group: noop,
  ungroup: noop,
  remove: noop,
  locked: false,
  toggleLock: noop,
  unlockAll: noop,
};

const Valve = (): null => {
  Control.Parts.usePart("valve", "XV-1", [1]);
  return null;
};

const TAKE = "Take control";
const TAKE_ABSOLUTE = "Take absolute control";
const RETURN = "Return control";

describe("Schematic.Menu.ControlItems", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });

  const open = async (
    held: Held[],
    context: Partial<SchematicMenu.ContextValue> = {},
    disabled?: boolean,
  ) => {
    const ui: ReactElement = (
      <TestProvider disabled={disabled}>
        <Valve />
        <SchematicMenu.Context value={{ ...CONTEXT, ...context }}>
          <Menu.Menu>
            <SchematicMenu.ControlItems />
          </Menu.Menu>
        </SchematicMenu.Context>
      </TestProvider>
    );
    const result = render(ui, {
      registry: control.registry,
      synnax: { props: null },
    });
    await act(async () => {});
    await control.hold(...held);
    const items = (): string[] =>
      result.queryAllByRole("menuitem").map((el) => el.textContent ?? "");
    return { items, pick: async (name: string) => await click(result.getByText(name)) };
  };

  it.each<[string, Omit<Held, "channel"> | null, string[]]>([
    ["nobody has control", null, [TAKE, TAKE_ABSOLUTE]],
    ["an automation has control", { key: "purge" }, [TAKE, TAKE_ABSOLUTE]],
    ["another has control at 254", { key: "purge", authority: 254 }, [TAKE_ABSOLUTE]],
    ["another has absolute control", { key: "purge", authority: 255 }, []],
    ["this schematic has control", { key: SELF }, [TAKE_ABSOLUTE, RETURN]],
    ["this schematic has absolute control", { key: SELF, authority: 255 }, [RETURN]],
  ])("should offer what a person can do when %s", async (_, held, expected) => {
    const { items } = await open(held == null ? [] : [{ ...held, channel: 1 }]);
    expect(items()).toEqual(expected);
  });

  it("should take, take absolute, and return only its symbol", async () => {
    const { pick } = await open([{ channel: 1, key: "purge" }]);
    await pick(TAKE);
    await pick(TAKE_ABSOLUTE);
    expect(control.takes).toEqual([
      { channels: [1], absolute: false },
      { channels: [1], absolute: true },
    ]);
    await control.hold({ channel: 1, key: SELF });
    await pick(RETURN);
    expect(control.returns).toEqual([[1]]);
  });

  it("should offer nothing for a symbol that sends no command", async () => {
    const { items } = await open([], { keys: ["tank"] });
    expect(items()).toEqual([]);
  });

  it("should offer nothing to a person who cannot take control", async () => {
    const { items } = await open([], {}, true);
    expect(items()).toEqual([]);
  });

  it("should act on the whole schematic away from a symbol", async () => {
    const { items } = await open([], { target: "canvas", keys: [] });
    await control.need(1);
    expect(items()).toEqual([TAKE]);
    await control.need();
    expect(items()).toEqual([]);
  });
});
