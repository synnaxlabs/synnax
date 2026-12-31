// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Button } from "@/button";
import { Flex } from "@/flex";
import { Icon } from "@/icon";
import { List } from "@/list";
import { Select } from "@/select";
import { computed, renderThemed } from "@/styletest";

describe("CreateListItem", () => {
  it("should take the height and font size of a small button when small", async () => {
    await renderThemed(
      <>
        <Button.CreateListItem size="small">Create</Button.CreateListItem>
        <Button.Button size="small">Save</Button.Button>
      </>,
    );
    const create = page.getByRole("button", { name: "Create" }).element();
    const save = page.getByRole("button", { name: "Save" }).element();
    expect(create.getBoundingClientRect().height).toBe(
      save.getBoundingClientRect().height,
    );
    expect(getComputedStyle(create).fontSize).toBe(getComputedStyle(save).fontSize);
  });

  it("should match a one-line item of the list above it by default", async () => {
    await renderThemed(
      <Flex.Box y empty>
        <Select.Frame<string, undefined> data={["alpha"]} onChange={() => {}}>
          <List.Scroll>
            <List.Items<string>>
              {({ key, ...p }) => (
                <Select.Item key={key} {...p} gap="small">
                  <Icon.Add />
                  {p.itemKey}
                </Select.Item>
              )}
            </List.Items>
          </List.Scroll>
        </Select.Frame>
        <Button.CreateListItem>Create</Button.CreateListItem>
      </Flex.Box>,
    );
    const create = page.getByRole("button", { name: "Create" }).element();
    const item = page.getByRole("option", { name: "alpha" }).element();
    const layout = (el: Element) => {
      const svg = el.querySelector("svg");
      assertDefined(svg);
      const range = document.createRange();
      range.selectNodeContents(el);
      range.setStartAfter(svg);
      const { left, right, height } = el.getBoundingClientRect();
      const icon = svg.getBoundingClientRect().left;
      // WebKit places text at fractions of a pixel.
      const text = Math.round(range.getBoundingClientRect().left);
      return { left, right, height, icon, text, fontSize: computed(el, "font-size") };
    };
    expect(layout(create)).toEqual(layout(item));
  });
});
