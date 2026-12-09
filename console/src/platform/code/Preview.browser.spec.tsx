// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Arc } from "@synnaxlabs/pluto";
import { act, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Code } from "@/platform/code";
import { MONACO_TIMEOUT, renderWithConsole } from "@/testutil";

const CODE = Array.from({ length: 30 }, (_, i) => `x${i} := ${i}`).join("\n");

interface BoxProps {
  height: string;
  lines?: number;
}

/** A pane of a fixed height, which the preview shrinks to fit. */
const Box = ({ height, lines }: BoxProps): ReactElement => (
  <div style={{ display: "flex", flexDirection: "column", height }}>
    <Code.Preview code={CODE} language={Arc.NAME} lines={lines} />
  </div>
);

const nextFrame = async (): Promise<void> =>
  await new Promise((resolve) => requestAnimationFrame(() => resolve()));

/** Renders the box and waits for Monaco to render the code, its last update. */
const renderWithMonaco = async (box: ReactElement) => {
  const result = await renderWithConsole(box);
  await waitFor(
    () => expect(result.container.querySelector("pre span")).not.toBeNull(),
    { timeout: MONACO_TIMEOUT },
  );
  return result;
};

describe("Code.Preview", { timeout: MONACO_TIMEOUT }, () => {
  it("should show the line count when the height of its box cuts the code", async () => {
    const { findByText } = await renderWithMonaco(<Box height="10rem" />);
    expect(await findByText("30 lines")).toBeTruthy();
  });

  it("should show the line count when its line limit cuts the code", async () => {
    const { findByText } = await renderWithMonaco(<Box height="200rem" lines={12} />);
    expect(await findByText("30 lines")).toBeTruthy();
  });

  it("should show no line count when the code fits", async () => {
    const { queryByText } = await renderWithMonaco(<Box height="200rem" />);
    await act(async () => {
      await nextFrame();
      await nextFrame();
    });
    expect(queryByText("30 lines")).toBeNull();
  });
});
