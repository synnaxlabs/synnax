// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, render } from "@testing-library/react";
import { vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend } from "@/native/testutil";
import { Window } from "@/window";

/** Renders the window on a native side that a spec controls. */
export const renderWindow = (
  snapshot: Core.Snapshot,
  platform?: Native.Bridge["platform"],
  overrides?: Partial<Native.Bridge>,
) => {
  let setCore: (snapshot: Core.Snapshot) => void = () => {};
  let ask: (question: Core.Question) => void = () => {};
  const spies = {
    change: vi.fn(),
    check: vi.fn(),
    checkRelease: vi.fn(),
    chooseFile: vi.fn(),
    chooseFolder: vi.fn(),
    dismissMove: vi.fn(),
    dismissUpdate: vi.fn(),
    openConsole: vi.fn(),
    saveCertificate: vi.fn(),
    showData: vi.fn(),
    showIcon: vi.fn(),
    showOldData: vi.fn(),
    showSettings: vi.fn(),
  };
  const bridge = pretend(snapshot, {
    ...spies,
    ...(platform != null && { platform }),
    ...overrides,
    watchCore: (onChange) => {
      setCore = onChange;
      onChange(snapshot);
      return () => {};
    },
    watchQuestion: (onAsk) => {
      ask = onAsk;
      return () => {};
    },
  });
  render(
    <Native.Provider bridge={bridge}>
      <Window />
    </Native.Provider>,
  );
  return {
    ...spies,
    setCore: (next: Core.Snapshot) => act(() => setCore(next)),
    ask: (question: Core.Question) => act(() => ask(question)),
  };
};
