// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { type ReactElement, useState } from "react";
import { describe, expect, it } from "vitest";
import { server, userEvent } from "vitest/browser";

import { Input } from "@/input";
import { List } from "@/list";
import { Select } from "@/select";
import { Shortcut } from "@/shortcut";
import { computed, renderThemed } from "@/styletest";

interface LinesProps {
  initial: string[];
  disabled: boolean;
}

const Lines = ({ initial, disabled }: LinesProps): ReactElement => {
  const [value, setValue] = useState<string[]>(initial);
  const [favorite, setFavorite] = useState(false);
  return (
    <Shortcut.Provider>
      <Select.Frame<string, undefined>
        multiple
        data={["a", "b"]}
        value={value}
        onChange={setValue}
      >
        <List.Scroll>
          <List.Items<string>>
            {({ key, ...props }) => (
              <Select.Item<string> key={key} {...props} checkable disabled={disabled}>
                <Input.Checkbox
                  value={favorite}
                  onChange={setFavorite}
                  reveal={!favorite}
                  aria-label="Favorite"
                />
                {`line ${props.itemKey}`}
              </Select.Item>
            )}
          </List.Items>
        </List.Scroll>
      </Select.Frame>
    </Shortcut.Provider>
  );
};

interface Line {
  item: HTMLElement;
  box: Element;
  input: HTMLInputElement;
  star: Element;
  starInput: HTMLInputElement;
  ring: Element;
}

const renderLines = async (
  initial: string[] = [],
  disabled: boolean = false,
): Promise<(key: string) => Line> => {
  await renderThemed(<Lines initial={initial} disabled={disabled} />);
  return (key) => {
    const item = document.getElementById(key)!;
    const checkboxes = item.querySelectorAll(".lyra-input__checkbox");
    const box = mustAt(checkboxes, 0);
    const star = mustAt(checkboxes, 1);
    return {
      item,
      box,
      input: box.querySelector("input")!,
      star,
      starInput: star.querySelector("input")!,
      ring: box.querySelector(".lyra-input__checkbox-indicator")!,
    };
  };
};

const shown = async (el: Element): Promise<void> => {
  await expect.poll(() => computed(el, "opacity")).toBe("1");
};

const hidden = async (el: Element): Promise<void> => {
  await expect.poll(() => computed(el, "opacity")).toBe("0");
};

describe("Check: the checkbox of a checkable line under keyboard focus", () => {
  it.skipIf(server.browser === "webkit")(
    "should show the checkbox and its focus ring when Tab moves the focus onto it",
    async () => {
      const { box, input, ring } = (await renderLines())("a");
      await hidden(box);
      await userEvent.tab();
      expect(document.activeElement).toBe(input);
      await shown(box);
      expect(computed(ring, "outline-style")).toBe("solid");
    },
  );

  it("should move the shown checkbox with the keyboard focus from line to line", async () => {
    const find = await renderLines();
    const a = find("a");
    const b = find("b");
    a.input.focus({ focusVisible: true });
    await shown(a.box);
    await hidden(b.box);
    b.input.focus({ focusVisible: true });
    await hidden(a.box);
    await shown(b.box);
    b.input.blur();
    await hidden(b.box);
  });

  it("should keep a focused checkbox shown when Space clears it", async () => {
    const { box, input } = (await renderLines(["a"]))("a");
    input.focus({ focusVisible: true });
    await userEvent.keyboard(" ");
    await expect.poll(() => input.checked).toBe(false);
    expect(box.classList.contains("lyra--reveal")).toBe(true);
    await shown(box);
  });

  it("should hide the checkbox once the pointer leaves after a click checks and clears it", async () => {
    const find = await renderLines();
    const { item, box, input, ring } = find("a");
    await userEvent.hover(item);
    await userEvent.click(box);
    await expect.poll(() => input.checked).toBe(true);
    await userEvent.click(box);
    await expect.poll(() => input.checked).toBe(false);
    if (server.browser === "chromium") expect(document.activeElement).toBe(input);
    await userEvent.hover(find("b").item);
    await userEvent.unhover(find("b").item);
    await hidden(box);
    expect(computed(ring, "outline-style")).toBe("none");
  });

  it("should show the favorite star in the line's content under keyboard focus", async () => {
    const { star, starInput } = (await renderLines())("a");
    await hidden(star);
    starInput.focus({ focusVisible: true });
    await shown(star);
  });

  it("should show a checked box with no focus and no hover", async () => {
    const { box } = (await renderLines(["a"]))("a");
    await shown(box);
  });

  it("should keep the checkbox of a disabled line hidden, since it takes no focus", async () => {
    const { box, input } = (await renderLines([], true))("a");
    input.focus({ focusVisible: true });
    expect(document.activeElement).not.toBe(input);
    await hidden(box);
  });
});
