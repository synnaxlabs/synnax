// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { computed, renderThemed } from "@synnaxlabs/lyra/styletest";
import { fireEvent } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Command } from "@/vis/command";

const look = (el: Element): string[] =>
  ["background-color", "border-top-color", "color"].map((p) => computed(el, p));

const looks = async (el: Element): Promise<string[][]> => {
  const rest = look(el);
  await userEvent.hover(el);
  const hover = look(el);
  fireEvent.mouseDown(el);
  await expect.poll(() => look(el)).not.toEqual(hover);
  const press = look(el);
  fireEvent.mouseUp(el);
  return [rest, hover, press];
};

describe("Field", () => {
  const mount = async (dirty: boolean): Promise<[Element, Element]> => {
    const { getByRole } = await renderThemed(
      <>
        <Command.Field dirty={dirty}>
          <Command.SetButton />
        </Command.Field>
        <Button.Button variant="filled">Filled</Button.Button>
      </>,
    );
    return [
      getByRole("button", { name: "Set" }).element(),
      getByRole("button", { name: "Filled" }).element(),
    ];
  };

  it("should draw the Set button of an edit as a filled button in each state", async () => {
    const [set, filled] = await mount(true);
    expect(await looks(set)).toEqual(await looks(filled));
  });

  it("should draw the Set button in gray with no edit", async () => {
    const [set, filled] = await mount(false);
    expect(look(set)).not.toEqual(look(filled));
  });
});
