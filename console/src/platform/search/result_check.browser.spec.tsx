// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore presure pressuure

import type { channel } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { List } from "@synnaxlabs/lyra/list";
import { DataType, id } from "@synnaxlabs/x";
import { act, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Palette } from "@/platform/palette";
import { Search } from "@/platform/search";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

// The text of the description line that the result shows for the term, or null when
// the result shows none.
const shownText = async (
  { name, handle, description }: channel.Channel,
  term: string,
): Promise<string | null> => {
  const { wrapper } = await createConsoleWrapper({ client: null });
  const Item = (props: List.ItemProps<string>) => (
    <Search.Row
      {...props}
      onSelect={() => {}}
      name={name}
      icon={<Icon.Channel />}
      handle={handle}
      description={description}
    />
  );
  const renderItem = Component.renderProp(Item);
  await act(async () => {
    render(
      <Dialog.Frame variant="modal" visible>
        <Palette.BaseList<{ key: string }>
          data={["result"]}
          value={term}
          onChange={() => {}}
          search={() => {}}
          listItem={renderItem}
          inputPlaceholder={<>Search</>}
        />
      </Dialog.Frame>,
      { wrapper },
    );
  });
  return document.querySelector(".console-palette__description")?.textContent ?? null;
};

describe("Check: a search result that matches the handle", () => {
  it.each([
    ["a word of the handle", "inlet_pressure_upstream", "inlet", "inlet"],
    ["a word after a dash", "ox-press-line", "press", "press"],
    ["a word with one typo", "inlet_pressure_upstream", "presure", "pressure"],
    ["a word with one letter added", "inlet_pressure_line", "pressuure", "pressure"],
  ])("should show why it matched for %s", async (_, prefix, term, word) => {
    const ch = await client.channels.create({
      name: `Check ${id.create()}`,
      handle: `${prefix}_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const found = await client.channels.retrieve({ searchTerm: term });
    expect(found.map((c) => c.key)).toContain(ch.key);
    const shown = await shownText(ch, term);
    expect(shown).toContain(word);
  });
});

describe("Check: a search result that matches its description", () => {
  it.each([
    [
      "a word of the description",
      "Measures the inlet pressure upstream of the valve",
      "inlet",
      "inlet",
    ],
    [
      "a word after a slash",
      "Reads the valve open/close state from the limit switch",
      "close",
      "close",
    ],
    [
      "a word with one typo",
      "Measures the inlet pressure upstream of the valve",
      "presure",
      "pressure",
    ],
    ["a word after a dash", "Reads the ox-press line pressure", "press", "press"],
    [
      "a word with one letter added",
      "Measures the inlet pressure upstream of the valve",
      "pressuure",
      "pressure",
    ],
  ])("should show why it matched for %s", async (_, description, term, word) => {
    const ch = await client.channels.create({
      name: `check_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
      description,
    });
    const found = await client.channels.retrieve({ searchTerm: term });
    expect(found.map((c) => c.key)).toContain(ch.key);
    const shown = await shownText(ch, term);
    expect(shown).toContain(word);
  });
});
