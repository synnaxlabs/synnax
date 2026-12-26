// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Toolbar } from "@/platform/toolbar";
import { renderWithConsole } from "@/testutil";

interface Item {
  key: string;
  name: string;
}

const ITEMS: Item[] = [
  { key: "text", name: "Text" },
  { key: "readout", name: "Readout" },
];

const Items = (): ReactElement => {
  const { data, getItem } = List.useStaticData<string, Item>({ data: ITEMS });
  return (
    <List.Frame<string, Item> data={data} getItem={getItem}>
      <Toolbar.PaletteList>
        <List.Items<string, Item>>
          {({ key, itemKey, index }) => (
            <Toolbar.PaletteItem key={key} itemKey={itemKey} index={index}>
              <small>{itemKey}</small>
            </Toolbar.PaletteItem>
          )}
        </List.Items>
      </Toolbar.PaletteList>
    </List.Frame>
  );
};

const renderPalette = async (changing: boolean) => {
  await act(async () => {
    await renderWithConsole(
      <Toolbar.Palette changing={changing} style={{ width: 400, height: 200 }}>
        <Items />
      </Toolbar.Palette>,
    );
  });
  const palette = document.querySelector<HTMLElement>(".console-toolbar__palette");
  const item = (await screen.findByText("text")).closest<HTMLElement>(
    ".console-toolbar__palette-item",
  );
  assertDefined(palette);
  assertDefined(item);
  return { palette, item };
};

describe("Toolbar.Palette", () => {
  it("should frame the items while a click changes the selection", async () => {
    const { palette } = await renderPalette(true);
    expect(computed(palette, "outline-style")).toBe("solid");
    expect(computed(palette, "outline-color")).toBe(
      resolve("var(--pluto-selected-border-color)"),
    );
  });

  it("should draw no frame otherwise", async () => {
    const { palette } = await renderPalette(false);
    expect(computed(palette, "outline-style")).toBe("none");
  });

  it("should give every item one size, side by side", async () => {
    const { item } = await renderPalette(false);
    const [first, second] = [item, item.nextElementSibling].map((el) => {
      assertDefined(el);
      return el.getBoundingClientRect();
    });
    expect([second.width, second.height]).toEqual([first.width, first.height]);
    expect(second.top).toBe(first.top);
    expect(second.left).toBeGreaterThanOrEqual(first.right);
  });
});
