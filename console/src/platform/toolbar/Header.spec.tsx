// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, screen } from "@testing-library/react";
import { type ReactElement, use } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Toolbar } from "@/platform/toolbar";
import { renderWithConsole } from "@/testutil";

// Errors.Fallback kicks off a source-map resolution effect; stub stacktrace-js at the
// library boundary so it doesn't hit the network.
vi.mock("stacktrace-js", () => ({
  default: {
    fromError: async () => {
      throw new Error("no maps in test env");
    },
  },
}));

const Read = ({ promise }: { promise: Promise<void> }): ReactElement => {
  use(promise);
  return <p>body</p>;
};

const Throw = (): ReactElement => {
  throw new Error("boom");
};

const renderToolbar = async (body: ReactElement) =>
  await renderWithConsole(
    <Toolbar.Content>
      <Toolbar.Header>
        <Toolbar.Title>Ranges</Toolbar.Title>
      </Toolbar.Header>
      <Toolbar.Body>{body}</Toolbar.Body>
    </Toolbar.Content>,
  );

describe("Toolbar.Body", () => {
  let consoleSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    consoleSpy = vi.spyOn(console, "error").mockImplementation(() => {});
  });

  afterEach(() => consoleSpy.mockRestore());

  it("keeps the header painted while the body's read is pending", async () => {
    const { promise, resolve } = Promise.withResolvers<void>();
    await renderToolbar(<Read promise={promise} />);
    expect(screen.getByText("Ranges")).toBeTruthy();
    expect(screen.queryByText("body")).toBeNull();
    await act(async () => resolve());
    expect(screen.getByText("body")).toBeTruthy();
  });

  it("keeps the header painted when the body crashes", async () => {
    await renderToolbar(<Throw />);
    expect(screen.getByText("Ranges")).toBeTruthy();
    expect(screen.getByText("boom", { exact: false })).toBeTruthy();
  });
});

describe("Toolbar.Header", () => {
  it("keeps its own class beside the class it is given", async () => {
    await renderWithConsole(
      <Toolbar.Header className="given">
        <Toolbar.Title>Ranges</Toolbar.Title>
      </Toolbar.Header>,
    );
    const classes = screen.getByText("Ranges").closest("header")?.classList;
    expect(classes?.contains("console-toolbar__header")).toBe(true);
    expect(classes?.contains("given")).toBe(true);
  });
});

describe("Toolbar.Title", () => {
  it("fades a long title on one line instead of wrapping it", async () => {
    await renderWithConsole(
      <Toolbar.Header>
        <Toolbar.Title>Ranges</Toolbar.Title>
      </Toolbar.Header>,
    );
    const { classList } = screen.getByText("Ranges");
    expect(classList.contains("lyra-text--overflow-fade")).toBe(true);
  });
});
