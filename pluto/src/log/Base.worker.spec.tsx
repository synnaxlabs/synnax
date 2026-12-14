// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { box, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { aether } from "@/aether/aether";
import { Errors } from "@/errors";
import { Log } from "@/log";
import { log, type LogEntry } from "@/log/aether";
import { logTest } from "@/log/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper, stubResizeObserver } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

const BINDINGS: Record<string, string[]> = {
  [Log.SELECT_ALL_COMMAND]: ["Mod+A"],
  [Log.CLEAR_SELECTION_COMMAND]: ["Escape"],
  [Log.HOLD_COMMAND]: ["H"],
};

const TEST_ID = "log-worker";

const ENTRIES: LogEntry[] = Array.from({ length: 500 }, (_, i) => ({
  channelKey: 1,
  timestamp: TimeStamp.seconds(i),
  value: `line ${i}`,
}));

const press = (init: KeyboardEventInit): void => {
  fireEvent.keyDown(document.body, init);
  fireEvent.keyUp(document.body, init);
};

const findLog = (c: aether.Component): log.Log | null => {
  if (c instanceof log.Log) return c;
  if (!(c instanceof aether.Composite)) return null;
  for (const child of c.children) {
    const found = findLog(child);
    if (found != null) return found;
  }
  return null;
};

interface ControlsProps {
  hold: boolean;
  onToggle: () => void;
}

const Controls = ({ hold, onToggle }: ControlsProps): ReactElement => (
  <button onClick={onToggle}>{hold ? "Resume" : "Pause"}</button>
);

// The log as the Console mounts it: the caller holds the hold state, and the worker
// reports each pause and resume back to it.
const Host = (): ReactElement => {
  const [hold, setHold] = useState(false);
  return (
    <>
      <div className="pluto-canvas--lower2d" />
      <Log.Base telem={logTest.mockSourceSpec(TEST_ID)} hold={hold} onHold={setHold}>
        <Controls hold={hold} onToggle={() => setHold((h) => !h)} />
      </Log.Base>
    </>
  );
};

describe("Log.Base with its worker", () => {
  const resizes = stubResizeObserver();
  let unregister: () => void;

  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
      new DOMRect(0, 0, 400, 500),
    );
    const source = new logTest.MockSource();
    source.push(...ENTRIES);
    unregister = logTest.registerMockSource(TEST_ID, source);
  });

  afterEach(() => {
    unregister();
    vi.restoreAllMocks();
  });

  const mount = async () => {
    let root: aether.Root | null = null;
    const errors: Error[] = [];
    const recorder = canvasTest.record();
    const SynnaxWrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: { [log.Log.TYPE]: log.Log },
      renderContext: recorder,
      telemFactories: [new telemTest.TestFactory()],
      onRoot: (r) => (root = r),
    });
    const Wrapper: FC<PropsWithChildren> = ({ children }) => (
      <Errors.Boundary onError={(e) => errors.push(e)}>
        <SynnaxWrapper>
          <Shortcut.Provider bindings={BINDINGS} os="Linux">
            {children}
          </Shortcut.Provider>
        </SynnaxWrapper>
      </Errors.Boundary>
    );
    const { container } = render(<Host />, { wrapper: Wrapper });
    const leaf = (): log.Log => {
      const found = root == null ? null : findLog(root);
      if (found == null) throw new Error("the log is not mounted");
      return found;
    };
    const div = container.querySelector(".pluto-log");
    if (!(div instanceof HTMLElement)) throw new Error(".pluto-log not found");
    act(() => resizes.forEach((resize) => resize()));
    await waitFor(() => {
      expect(box.area(leaf().state.region)).toBeGreaterThan(0);
      expect(leaf().state.empty).toBe(false);
    });
    // The recorder keeps each draw request, so the spec draws once as the loop would.
    // A press hits the rows of the last draw.
    act(() => recorder.renderLast(log.Log.TYPE));
    return { leaf, div, errors };
  };

  it("should give each field of the log state one writer", async () => {
    const { leaf, div, errors } = await mount();
    fireEvent.wheel(div, { deltaY: -100 });
    await screen.findByRole("button", { name: "Resume" });
    fireEvent.wheel(div, { deltaY: 100 });
    await screen.findByRole("button", { name: "Pause" });
    fireEvent.wheel(div, { deltaY: -100 });
    await screen.findByRole("button", { name: "Resume" });
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(leaf().state.scrolling).toBe(false));
    press({ code: "KeyH", key: "h" });
    await screen.findByRole("button", { name: "Resume" });
    press({ code: "KeyH", key: "h" });
    await screen.findByRole("button", { name: "Pause" });

    fireEvent.mouseDown(div, { button: 0, clientX: 10, clientY: 100 });
    fireEvent.mouseMove(window, { buttons: 1, clientX: 10, clientY: 200 });
    fireEvent.mouseMove(window, { buttons: 1, clientX: 10, clientY: -20 });
    fireEvent.mouseUp(window);
    fireEvent.mouseDown(div, { button: 0, shiftKey: true, clientX: 10, clientY: 300 });
    press({ code: "KeyA", key: "a", ctrlKey: true });
    press({ code: "Escape", key: "Escape" });

    fireEvent.click(screen.getByRole("button", { name: /Pause|Resume/ }));
    await waitFor(() => expect(leaf().state.scrolling).toBe(true));
    await screen.findByRole("button", { name: "Resume" });
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await screen.findByRole("button", { name: "Pause" });
    expect(leaf().state.scrolling).toBe(false);
    expect(errors).toEqual([]);
  });

  // The caller's pause control reads hold, so each pause of the worker must reach it.
  it.each<[string, (div: HTMLElement) => void]>([
    ["a wheel up", (div) => fireEvent.wheel(div, { deltaY: -100 })],
    [
      "a drag past the top",
      (div) => {
        fireEvent.mouseDown(div, { button: 0, clientX: 10, clientY: 100 });
        fireEvent.mouseMove(window, { buttons: 1, clientX: 10, clientY: -20 });
        fireEvent.mouseUp(window);
      },
    ],
  ])("should show the caller's hold as paused after %s", async (_, run) => {
    const { leaf, div, errors } = await mount();
    expect(screen.getByRole("button", { name: "Pause" })).toBeDefined();
    run(div);
    await screen.findByRole("button", { name: "Resume" });
    expect(leaf().state.scrolling).toBe(true);
    expect(errors).toEqual([]);
  });
});
