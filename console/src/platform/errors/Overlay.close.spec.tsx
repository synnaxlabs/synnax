// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift, MAIN_WINDOW } from "@synnaxlabs/drift";
import { deep } from "@synnaxlabs/x";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { fireEvent, render, screen } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, { engine: "tauri" });
});

import { Errors } from "@/platform/errors";
import { Session } from "@/session";
import { createDriftStateWithWindow } from "@/session/window/testutil";
import { renderWithConsole } from "@/testutil";

const LABEL = "second";
const KEY = "second-key";

const WINDOW_LABELS = [MAIN_WINDOW, LABEL];

const RESPONSES: Record<string, unknown> = {
  "plugin:app|version": "9.9.9",
  "plugin:webview|get_all_webviews": WINDOW_LABELS.map((label) => ({
    label,
    windowLabel: label,
  })),
  "plugin:window|get_all_windows": WINDOW_LABELS,
  "plugin:window|scale_factor": 1,
  "plugin:window|is_visible": true,
  "plugin:window|is_minimized": false,
  "plugin:window|is_maximized": false,
  "plugin:window|is_fullscreen": false,
  "plugin:window|inner_position": { x: 0, y: 0 },
  "plugin:window|inner_size": { width: 800, height: 600 },
  "plugin:window|available_monitors": [],
};

const Boom = (): ReactElement => {
  throw new Error("kaboom detonated");
};

const crash = (Overlay: FC<PropsWithChildren>) => (
  <Overlay>
    <Boom />
  </Overlay>
);

describe("Errors.Overlay in a second app window", () => {
  let destroyed: unknown[];

  // The store of the main window, on the real Tauri runtime.
  const createMainStore = async (): Promise<Session.Store> => {
    mockWindows(MAIN_WINDOW, LABEL);
    const store = await Session.createStore({
      runtime: Session.Runtime.createDrift<Session.State, Session.Action>({}, "tauri"),
      preloadedState: deep.copy({
        ...Session.ZERO_STATE,
        [Drift.SLICE_NAME]: createDriftStateWithWindow(KEY, LABEL),
      }),
      enablePersistence: false,
      enablePrerender: false,
    });
    [MAIN_WINDOW, KEY].forEach((windowKey) =>
      store.dispatch(Session.Nav.showBottom({ windowKey })),
    );
    return store;
  };

  beforeEach(() => {
    destroyed = [];
    vi.spyOn(console, "error").mockImplementation(() => {});
    mockIPC(
      (cmd, args) => {
        if (cmd === "plugin:window|destroy") destroyed.push(args);
        return RESPONSES[cmd] ?? null;
      },
      { shouldMockEvents: true },
    );
  });
  afterEach(() => {
    clearMocks();
    vi.restoreAllMocks();
  });

  it.each<[string, () => Promise<unknown>]>([
    ["without a store", async () => render(crash(Errors.OverlayWithoutStore))],
    [
      "with a store",
      async () => await renderWithConsole(crash(Errors.OverlayWithStore)),
    ],
  ])("should close only that window and drop its state %s", async (_, show) => {
    const main = await createMainStore();
    mockWindows(LABEL, MAIN_WINDOW);
    await show();
    fireEvent.click(await screen.findByRole("button", { name: "Close window" }));
    await vi.waitFor(() => expect(destroyed).toEqual([{ label: LABEL }]));
    const { drift, [Session.Nav.SLICE_NAME]: nav } = main.getState();
    expect(Object.keys(drift.windows)).toEqual([MAIN_WINDOW]);
    expect(Object.keys(nav.windows)).toEqual([MAIN_WINDOW]);
  });
});
