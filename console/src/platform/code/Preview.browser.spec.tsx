// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useResize } from "@synnaxlabs/lyra/hooks";
import { Arc } from "@synnaxlabs/pluto";
import { act, waitFor } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useSyncExternalStore } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Code } from "@/platform/code";
import {
  getBySelector,
  MONACO_TIMEOUT,
  renderWithConsole,
  traceResizeLoops,
} from "@/testutil";

const CODE = Array.from({ length: 30 }, (_, i) => `x${i} := ${i}`).join("\n");

interface BoxProps extends PropsWithChildren {
  height: string;
  code?: string;
  lines?: number;
}

/** A pane of a fixed height, which the preview shrinks to fit. */
const Box = ({ height, code = CODE, lines, children }: BoxProps): ReactElement => (
  <div style={{ display: "flex", flexDirection: "column", height }}>
    <Code.Preview code={code} language={Arc.NAME} lines={lines} />
    {children}
  </div>
);

/**
 * Keeps its width in a store, as a visualization keeps its region. React renders a
 * store's change at once, with other pending updates. Its element is deeper than the
 * code, so the browser cannot report the code again in the same frame.
 */
const createStored = (): (() => ReactElement) => {
  let width = 0;
  let notify = (): void => {};
  const subscribe = (callback: () => void) => {
    notify = callback;
    return () => {};
  };
  const Stored = (): ReactElement => {
    const value = useSyncExternalStore(subscribe, () => width);
    const ref = useResize<HTMLSpanElement>((_, { offsetWidth }) => {
      width = offsetWidth;
      notify();
    });
    return (
      <div>
        <div>
          <span ref={ref} style={{ display: "block", height: 10 }} data-width={value} />
        </div>
      </div>
    );
  };
  return Stored;
};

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

  it("should wrap a long line inside its box, and count no lines", async () => {
    const line = `x := ${Array.from({ length: 80 }, (_, i) => i).join(" + ")}`;
    const { container, queryByText } = await renderWithMonaco(
      <Box height="10rem" code={line} />,
    );
    const code = getBySelector(container, "pre");
    expect(code.scrollWidth).toBeLessThanOrEqual(code.clientWidth);
    await waitFor(() =>
      expect(container.querySelector(".console-code-preview--cut")).not.toBeNull(),
    );
    expect(queryByText(/lines$/)).toBeNull();
  });

  it("should take no room from the code for the count", async () => {
    const { container, findByText } = await renderWithMonaco(<Box height="10rem" />);
    const count = (await findByText("30 lines")).getBoundingClientRect();
    const code = getBySelector(container, "pre").getBoundingClientRect();
    expect(count.top).toBeLessThan(code.bottom);
  });

  it("should not resize the code while the browser reports sizes", async () => {
    const loops: string[] = [];
    onTestFinished(traceResizeLoops((report) => loops.push(report)));
    const Stored = createStored();
    const { findByText } = await renderWithMonaco(
      <Box height="10rem">
        <Stored />
      </Box>,
    );
    expect(await findByText("30 lines")).toBeTruthy();
    await act(nextFrame);
    expect(loops).toEqual([]);
  });
});
