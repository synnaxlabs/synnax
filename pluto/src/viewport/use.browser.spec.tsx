// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, location } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import type { ReactElement, RefObject } from "react";
import { assert, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Viewport } from "@/viewport";

// The button sits in a corner, so most of the mask stays open for a press on the mask.
const MASK_STYLE = { position: "relative", width: 400, height: 300 } as const;
const BUTTON_STYLE = { position: "absolute", top: 8, left: 8 } as const;
const OPEN_POINT = { x: 300, y: 200 };
const VIEW = box.construct(0, 0, 1, 1, location.TOP_LEFT);
// Covers OPEN_POINT.
const SELECTION = box.construct(0.5, 0.25, 0.4, 0.5, location.TOP_LEFT);

interface PlotProps {
  onChange: Viewport.UseHandler;
  onPause?: () => void;
  handle?: RefObject<Viewport.UseRefValue | undefined>;
}

const Plot = ({ onChange, onPause, handle }: PlotProps): ReactElement => {
  const props = Viewport.use({ onChange, ref: handle });
  return (
    <Viewport.Mask {...props} role="group" aria-label="Plot" style={MASK_STYLE}>
      <button style={BUTTON_STYLE} onClick={onPause}>
        Pause
      </button>
    </Viewport.Mask>
  );
};

const clickPlot = (): Promise<void> =>
  userEvent.click(page.getByRole("group", { name: "Plot" }), { position: OPEN_POINT });

describe("Viewport.use", () => {
  it("should run the click of a button drawn over the viewport", async () => {
    const onPause = vi.fn();
    await renderThemed(<Plot onChange={vi.fn()} onPause={onPause} />);
    await userEvent.click(page.getByRole("button", { name: "Pause" }));
    expect(onPause).toHaveBeenCalledOnce();
  });

  it("should not report a click on a button drawn over the viewport", async () => {
    const onChange = vi.fn<Viewport.UseHandler>();
    await renderThemed(<Plot onChange={onChange} />);
    await userEvent.click(page.getByRole("button", { name: "Pause" }));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should report a click on the viewport itself", async () => {
    const onChange = vi.fn<Viewport.UseHandler>();
    await renderThemed(<Plot onChange={onChange} />);
    await clickPlot();
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ mode: "click" }));
  });

  it("should report a click inside a shown selection", async () => {
    const onChange = vi.fn<Viewport.UseHandler>();
    const handle: RefObject<Viewport.UseRefValue | undefined> = { current: undefined };
    await renderThemed(<Plot onChange={onChange} handle={handle} />);
    const { current } = handle;
    assert(current != null);
    act(() => current.sync(VIEW, SELECTION));
    await clickPlot();
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ mode: "click" }));
  });
});
