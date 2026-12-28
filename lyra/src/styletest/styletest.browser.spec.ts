// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Theming } from "@/theming";

// A Response read of a Blob is the read that WebKit most often settles outside a
// script. Without the frame callback of setupBrowser, this many reads report a loop in
// most WebKit runs.
const READS = 1000;

const LOOP_MESSAGE = "ResizeObserver loop";

const isLoopError = (value: unknown): boolean =>
  value instanceof Error && value.message.startsWith(LOOP_MESSAGE);

/** @returns the ResizeObserver loop errors that the window reports. */
const watchLoops = (): string[] => {
  const loops: string[] = [];
  const handleError = ({ message }: ErrorEvent): void => {
    if (message.startsWith(LOOP_MESSAGE)) loops.push(message);
  };
  window.addEventListener("error", handleError);
  onTestFinished(() => window.removeEventListener("error", handleError));
  return loops;
};

describe("setupBrowser", () => {
  it.each(["family", "codeFamily"] as const)(
    "should draw the first text in the %s of the theme",
    async (key) => {
      const font = `16px ${Theming.SYNNAX_LIGHT.typography[key]}`;
      const text = document.createElement("span");
      text.style.font = font;
      text.textContent = "Main valve";
      document.body.append(text);
      onTestFinished(() => text.remove());
      const first = text.getBoundingClientRect().width;
      await document.fonts.load(font);
      expect(text.getBoundingClientRect().width).toBe(first);
    },
  );

  it("should run the reactions of a settled read before the observers of a frame", async () => {
    const loops = watchLoops();
    // A timer, not a frame callback, resizes the element, so the observer step of each
    // frame can be the first script that the frame runs.
    const resized = document.createElement("div");
    const changed = document.createElement("div");
    changed.style.height = "10px";
    document.body.append(resized, changed);
    const observer = new ResizeObserver(() => {});
    observer.observe(resized);
    observer.observe(changed);
    let height = 0;
    const timer = setInterval(() => {
      height = (height + 1) % 100;
      resized.style.height = `${height}px`;
    }, 2);
    onTestFinished(() => {
      clearInterval(timer);
      observer.disconnect();
      resized.remove();
      changed.remove();
    });
    const blob = new Blob([new Uint8Array(2000)]);
    for (let i = 0; i < READS; i++) {
      await new Response(blob).arrayBuffer();
      // As a render that the answer starts would.
      changed.style.height = changed.style.height === "10px" ? "12px" : "10px";
    }
    expect(loops).toEqual([]);
  });

  it("should still report a loop that an observer callback makes", async () => {
    // Vitest logs each loop error, which this spec makes on purpose.
    const record = console.error;
    const error = vi
      .spyOn(console, "error")
      .mockImplementation((...args: unknown[]) => {
        if (!isLoopError(args[0])) record(...args);
      });
    onTestFinished(() => error.mockRestore());
    const loops = watchLoops();
    const grower = document.createElement("div");
    grower.style.height = "10px";
    document.body.append(grower);
    const observer = new ResizeObserver(() => {
      grower.style.height = `${grower.offsetHeight + 1}px`;
    });
    observer.observe(grower);
    onTestFinished(() => {
      observer.disconnect();
      grower.remove();
    });
    await expect.poll(() => loops.length).toBeGreaterThan(0);
  });
});
