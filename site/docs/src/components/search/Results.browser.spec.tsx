// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Search } from "@/components/search";

const hit = (title: string, href = `/reference/${title}`) => ({
  objectID: title,
  title,
  href,
});

const openWith = async (hits: ReturnType<typeof hit>[]): Promise<void> => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({ json: async () => ({ hits }) })),
  );
  render(<Search.Search />);
  fireEvent.click(screen.getByRole("button", { name: /Search/ }));
  const input = document.querySelector<HTMLInputElement>(
    ".search-results__content input",
  )!;
  await act(async () => fireEvent.change(input, { target: { value: "read" } }));
};

const iconColors = (): string[] =>
  [...document.querySelectorAll<SVGElement>(".search-result__icon svg")].map(
    (el) => el.style.color,
  );

describe("Results", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("should name the dialog around them", () => {
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    expect(screen.getByRole("dialog", { name: "Search the docs" })).toBeTruthy();
  });

  it("should name the search field", () => {
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    expect(screen.getByRole("textbox", { name: "Search" })).toBeTruthy();
  });

  it("should put the results in a named list", () => {
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    const list = screen.getByRole("listbox", { name: "Results" });
    const options = within(list).getAllByRole("option");
    expect(options).not.toEqual([]);
    for (const option of options)
      expect(option.getAttribute("aria-description")).toBe("Suggested");
    const heading = within(list).getByText("Suggested");
    expect(heading.getAttribute("aria-hidden")).toBe("true");
  });

  it("should have no list when nothing matches", async () => {
    await openWith([]);
    expect(await screen.findByText("No results")).toBeTruthy();
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("should keep the latest results when an older query answers last", async () => {
    const pending: ((titles: string[]) => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise((resolve) =>
            pending.push((titles) =>
              resolve({
                json: async () => ({ hits: titles.map((title) => hit(title)) }),
              }),
            ),
          ),
      ),
    );
    render(<Search.Search />);
    fireEvent.click(screen.getByRole("button", { name: /Search/ }));
    const input = document.querySelector<HTMLInputElement>(
      ".search-results__content input",
    )!;
    fireEvent.change(input, { target: { value: "c" } });
    fireEvent.change(input, { target: { value: "channels" } });
    expect(pending).toHaveLength(2);
    await act(async () => pending[1](["newest"]));
    await act(async () => pending[0](["stale"]));
    const titles = [...document.querySelectorAll(".search-result__title")].map(
      (el) => el.textContent,
    );
    expect(titles).toEqual(["newest"]);
  });

  describe("Enter before the search answers", () => {
    const enterEarly = async () => {
      await openWith([hit("older")]);
      const opened: string[] = [];
      const handleClick = (e: MouseEvent): void => {
        const link = (e.target as Element).closest("a.search-result");
        if (link == null) return;
        e.preventDefault();
        opened.push(link.querySelector(".search-result__title")!.textContent);
      };
      document.addEventListener("click", handleClick, { capture: true });
      onTestFinished(() =>
        document.removeEventListener("click", handleClick, { capture: true }),
      );
      const { promise, resolve, reject } = Promise.withResolvers<unknown>();
      vi.stubGlobal(
        "fetch",
        vi.fn(() => promise),
      );
      const input = document.querySelector<HTMLInputElement>(
        ".search-results__content input",
      )!;
      await act(async () => fireEvent.change(input, { target: { value: "newer" } }));
      const type = (value: string) => fireEvent.change(input, { target: { value } });
      const enter = () => fireEvent.keyDown(input, { key: "Enter" });
      enter();
      expect(opened).toEqual([]);
      return { opened, type, enter, resolve, reject };
    };

    it("should open the first result of the text once it arrives", async () => {
      const { opened, resolve } = await enterEarly();
      await act(async () => resolve({ json: async () => ({ hits: [hit("newer")] }) }));
      expect(opened).toEqual(["newer"]);
    });

    it("should open only what the reader enters after the search fails", async () => {
      vi.spyOn(console, "error").mockImplementationOnce(() => {});
      const { opened, enter, reject } = await enterEarly();
      await act(async () => reject(new Error("offline")));
      expect(opened).toEqual([]);
      enter();
      expect(opened).toEqual(["older"]);
    });

    it("should open the result of a text typed right after a failure", async () => {
      vi.spyOn(console, "error").mockImplementationOnce(() => {});
      const { opened, type, enter, reject } = await enterEarly();
      await act(async () => reject(new Error("offline")));
      vi.stubGlobal(
        "fetch",
        vi.fn(async () => ({ json: async () => ({ hits: [hit("newest")] }) })),
      );
      await act(async () => {
        type("newest");
        enter();
      });
      expect(opened).toEqual(["newest"]);
    });
  });

  describe("logos", () => {
    const HITS = [
      hit("LabJack read task", "/reference/hardware/labjack/read-task"),
      hit("channels"),
    ];

    it("should draw a vendor logo in the text color", async () => {
      await openWith(HITS);
      expect(iconColors()).toEqual(["", ""]);
    });
  });
});
