// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import axe from "axe-core";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Feedback } from "@/components/feedback";
import { Search } from "@/components/search";
import { OPTIONS, violations } from "@/testutil/axe";

const check = async (): Promise<string[]> =>
  violations(await axe.run(screen.getByRole("dialog"), OPTIONS));

describe("accessibility of the dialogs", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("should pass axe in the feedback dialog", async () => {
    render(<Feedback.Button />);
    fireEvent.click(screen.getByText("Stuck? Let us know!"));
    expect(await check()).toEqual([]);
  });

  it("should pass axe in the feedback dialog with an error", async () => {
    render(<Feedback.Button />);
    fireEvent.click(screen.getByText("Stuck? Let us know!"));
    const type = (placeholder: string, value: string) =>
      fireEvent.change(screen.getByPlaceholderText(placeholder), { target: { value } });
    type("Gaal Dornik", "Gaal");
    type("gaal@streeling.edu", "not-an-email");
    type("What can we improve?", "Rename undone on deploy");
    fireEvent.click(screen.getByText("Send"));
    expect(screen.getByText("Enter a valid email")).toBeDefined();
    expect(await check()).toEqual([]);
  });

  it("should pass axe in the search dialog", async () => {
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    expect(await check()).toEqual([]);
  });

  it("should pass axe in the search dialog with results", async () => {
    const hits = [{ objectID: "1", title: "Channels", href: "/reference/channels" }];
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({ json: async () => ({ hits }) })),
    );
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "channels" } });
    await screen.findByRole("option");
    expect(await check()).toEqual([]);
  });

  it("should pass axe in the search dialog with no results", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({ json: async () => ({ hits: [] }) })),
    );
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    // "No results" also shows before the search answers.
    await act(async () =>
      fireEvent.change(screen.getByRole("textbox"), { target: { value: "xyz" } }),
    );
    expect(screen.getByText("No results")).toBeDefined();
    expect(await check()).toEqual([]);
  });
});
