// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Mock, vi } from "vitest";

/** The log state that the Aether mock reports until a test overrides it. */
export const DEFAULT_STATE = {
  region: { one: { x: 0, y: 0 }, two: { x: 400, y: 500 } },
  scrolling: false,
  empty: true,
  visible: true,
  channelNamesHidden: false,
  timestampPrecision: 0,
  channelNames: {},
  channels: [],
  telem: { type: "noop-log-source", props: {}, variant: "source", valueType: "log" },
  font: "p",
  color: "#00000000",
  overshoot: { x: 0, y: 0 },
  selectionStart: -1,
  selectionEnd: -1,
  selectionStartChar: -1,
  selectionEndChar: -1,
  selectionEmpty: false,
  searchedTo: "",
  jumpStatus: "",
};

const LINES = [
  { text: "<one>", color: "" },
  { text: "two", color: "#ff0000" },
];

/** The `Aether.use` mock's log state, its setter, and the method spies. */
export interface AetherSetup {
  setState: Mock;
  state: Record<string, unknown>;
  selection: Mock;
  hold: Mock<(paused: boolean) => Promise<boolean>>;
  wheel: Mock;
  press: Mock;
  drag: Mock;
  release: Mock;
  selectAll: Mock;
  clearSelection: Mock;
  jump: Mock;
}

/**
 * Returns a function that makes the mock of `Aether.use` report the log state with the
 * overrides.
 */
export const createAetherSetup =
  (use: Mock) =>
  (overrides: Record<string, unknown> = {}, partial = false): AetherSetup => {
    const setState = vi.fn();
    const state = { ...DEFAULT_STATE, ...overrides };
    const methods = {
      selection: vi.fn(async () => ({ lines: LINES, partial })),
      hold: vi.fn(async (paused: boolean) => paused),
      wheel: vi.fn(),
      press: vi.fn(),
      drag: vi.fn(),
      release: vi.fn(),
      selectAll: vi.fn(),
      clearSelection: vi.fn(),
      jump: vi.fn(),
    };
    use.mockReturnValue(["test-key", state, setState, methods]);
    return { setState, state, ...methods };
  };

/** @returns the initial state of the first log that the `Aether.use` mock mounted. */
export const initialStateOf = (use: Mock): Record<string, unknown> =>
  use.mock.calls[0][0].initialState;

/**
 * Returns the Aether module with `Aether.use` routed to mockUse for the log type, for a
 * `vi.mock("@/aether")` factory. The other Aether consumers, such as Status and Flux,
 * get the real implementation through the test providers.
 */
export const mockLogAether = async (
  importOriginal: <T>() => Promise<T>,
  mockUse: Mock,
): Promise<Record<string, unknown>> => {
  // vitest types importOriginal only through import() annotations, which lint forbids.
  const actual = await importOriginal<Record<string, unknown>>();
  const realAether = actual.Aether as Record<string, unknown>;
  return {
    ...actual,
    Aether: {
      ...realAether,
      use: (...args: unknown[]) => {
        const opts = args[0] as { type?: string } | undefined;
        if (opts?.type === "log") return mockUse(...args);
        return (realAether.use as (...a: unknown[]) => unknown)(...args);
      },
    },
  };
};
