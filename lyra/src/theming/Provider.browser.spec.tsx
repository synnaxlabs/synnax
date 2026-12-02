// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { flushSync } from "react-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "vitest-browser-react";

import { Button } from "@/button";
import { computed, withMotionAsync } from "@/styletest";
import { Theming } from "@/theming";

const FADE = { background: "var(--pluto-gray-l3)", transition: "background 0.15s" };

describe("Theming.Provider", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it.each([
    ["a button", <Button.Button key="el" variant="outlined" />],
    ["an element with its own transition", <div key="el" role="button" style={FADE} />],
  ])("should switch the colors of %s inside a view transition", async (_, element) => {
    let toggle = (): void => {};
    const Toggle = (): null => {
      toggle = Theming.useContext().toggleTheme;
      return null;
    };
    const el = (
      await render(
        <Theming.Provider>
          <Toggle />
          {element}
        </Theming.Provider>,
      )
    )
      .getByRole("button")
      .element();
    const background = (): string => computed(el, "background-color");
    const before = background();
    const start = vi.spyOn(document, "startViewTransition");
    await withMotionAsync(async () => {
      flushSync(toggle);
      expect(start).toHaveBeenCalledTimes(1);
      const transition = start.mock.results[0].value as ViewTransition;
      expect(background()).toBe(before);
      await transition.updateCallbackDone;
      expect(background()).not.toBe(before);
      expect(el.getAnimations()).toHaveLength(0);
      await transition.finished;
    });
  });
});
