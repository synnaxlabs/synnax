// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { configure, getConfig, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { createElementError } from "@/testutil";

const MARKER = "query-spec-marker";

const count = (text: string, part: string): number => text.split(part).length - 1;

describe("createElementError", () => {
  const initial = getConfig().getElementError;
  beforeEach(() => {
    configure({ getElementError: createElementError() });
    document.body.innerHTML = `<div id="${MARKER}"></div>`;
  });
  afterEach(() => {
    configure({ getElementError: initial });
    document.body.innerHTML = "";
  });

  it("should print the DOM for a query outside a wait", () => {
    expect(() => screen.getByText("absent")).toThrow(MARKER);
  });

  it("should name the error as Testing Library does", () => {
    let name: string | undefined;
    try {
      screen.getByText("absent");
    } catch (e) {
      if (e instanceof Error) ({ name } = e);
    }
    expect(name).toBe("TestingLibraryElementError");
  });

  it("should print no DOM for a failed try of a wait", async () => {
    const messages: string[] = [];
    const build = createElementError();
    configure({
      getElementError: (message, container) => {
        const error = build(message, container);
        messages.push(error.message);
        return error;
      },
    });
    await expect(
      waitFor(() => screen.getByText("absent"), { timeout: 100 }),
    ).rejects.toThrow(MARKER);
    const tries = messages.slice(0, -1);
    expect(tries.length).toBeGreaterThan(0);
    for (const message of tries) expect(message).not.toContain(MARKER);
  });

  it("should print the DOM once when a find times out", async () => {
    let message = "";
    try {
      await screen.findByText("absent", undefined, { timeout: 100 });
    } catch (e) {
      if (e instanceof Error) ({ message } = e);
    }
    expect(message).toContain("Unable to find an element with the text: absent");
    expect(count(message, MARKER)).toBe(1);
  });

  it("should print at most the given number of characters", () => {
    configure({ getElementError: createElementError(10) });
    let message = "";
    try {
      screen.getByText("absent");
    } catch (e) {
      if (e instanceof Error) ({ message } = e);
    }
    expect(message).not.toContain(MARKER);
    expect(message).toContain("Unable to find an element with the text: absent");
  });
});
