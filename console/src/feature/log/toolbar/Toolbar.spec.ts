// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Toolbar } from "@/feature/log/toolbar";
import { renderLog } from "@/feature/log/toolbar/testutil";
import { Session } from "@/session";
import { inWindow } from "@/session/window/testutil";
import type { ConsolePreloadedState } from "@/testutil";

const preloadedState = (
  key: string,
  logState: Partial<Session.Log.State> = {},
): ConsolePreloadedState => ({
  [Session.Log.SLICE_NAME]: {
    ...Session.Log.ZERO_SLICE_STATE,
    windows: inWindow({ [key]: { ...Session.Log.ZERO_STATE, ...logState } }),
  },
});

const renderToolbar = (name = uniqueName("Test Log")) =>
  renderLog(Toolbar, {
    log: { name },
    preloadedState: (key) => preloadedState(key),
  });

describe("log/toolbar/Toolbar", () => {
  it("displays the log name in the title", async () => {
    const name = uniqueName("My Log");
    await renderToolbar(name);
    expect(await screen.findByText(name)).toBeDefined();
  });

  it("renders both tab buttons", async () => {
    await renderToolbar();
    expect(await screen.findByText("Channels")).toBeDefined();
    expect(screen.getByText("Properties")).toBeDefined();
  });

  it("defaults to the channels tab", async () => {
    await renderToolbar();
    expect(await screen.findByText("Add channel")).toBeDefined();
  });

  it("switches to the Properties tab when clicked", async () => {
    await renderToolbar();
    await screen.findByText("Add channel");
    fireEvent.click(screen.getByText("Properties"));
    expect(await screen.findByText("Show channel names")).toBeDefined();
  });

  it("switches back to the channels tab", async () => {
    await renderToolbar();
    await screen.findByText("Add channel");
    fireEvent.click(screen.getByText("Properties"));
    await screen.findByText("Show channel names");
    fireEvent.click(screen.getByText("Channels"));
    expect(await screen.findByText("Add channel")).toBeDefined();
  });
});
