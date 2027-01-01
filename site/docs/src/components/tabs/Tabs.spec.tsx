// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";
import { renderToString } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { Tabs } from "@/components/tabs";

const TABS = [
  { tabKey: "python", name: "Python" },
  { tabKey: "typescript", name: "TypeScript" },
  { tabKey: "cpp", name: "C++" },
  { tabKey: "arc", name: "Arc", optional: true },
];

const keys = (page: ReactElement): (string | undefined)[] => {
  document.body.innerHTML = renderToString(page);
  return [...document.querySelectorAll<HTMLElement>('[role="tab"]')].map(
    (tab) => tab.dataset.tabKey,
  );
};

describe("Tabs", () => {
  it("should show every tab in order by default", () => {
    expect(keys(<Tabs.Tabs tabs={TABS} />)).toEqual(["python", "typescript", "cpp"]);
  });

  it("should leave out excluded tabs", () => {
    expect(keys(<Tabs.Tabs tabs={TABS} exclude={["typescript"]} />)).toEqual([
      "python",
      "cpp",
    ]);
  });

  it("should show an optional tab only in a block that fills its slot", () => {
    expect(keys(<Tabs.Tabs tabs={TABS} />)).not.toContain("arc");
    expect(keys(<Tabs.Tabs tabs={TABS} arc={<p>Arc</p>} />)).toEqual([
      "python",
      "typescript",
      "cpp",
      "arc",
    ]);
  });

  it("should show priority tabs first and keep the order of the rest", () => {
    expect(keys(<Tabs.Tabs tabs={TABS} priority={["cpp"]} />)).toEqual([
      "cpp",
      "python",
      "typescript",
    ]);
  });

  describe("missing tabs", () => {
    const notes = (page: ReactElement): Record<string, string> => {
      document.body.innerHTML = renderToString(page);
      return Object.fromEntries(
        [...document.querySelectorAll<HTMLElement>("[data-tabs-missing]")].map((n) => [
          n.dataset.tabsMissing,
          n.textContent,
        ]),
      );
    };

    it("should keep a hidden note for each tab the block leaves out", () => {
      document.body.innerHTML = renderToString(
        <Tabs.Tabs tabs={TABS} notesMissing exclude={["cpp"]} />,
      );
      const note = document.querySelector<HTMLElement>('[data-tabs-missing="cpp"]');
      expect(note?.hidden).toBe(true);
      expect(note?.textContent).toBe("Not available in C++.");
    });

    it("should leave out an unavailable tab and give its reason", () => {
      const page = <Tabs.Tabs tabs={TABS} unavailable={{ cpp: "It has no client." }} />;
      expect(keys(page)).toEqual(["python", "typescript"]);
      expect(notes(page).cpp).toBe("Not available in C++. It has no client.");
    });

    it("should keep a note for an optional tab the block does not fill", () => {
      expect(notes(<Tabs.Tabs tabs={TABS} notesMissing />)).toEqual({
        arc: "Not available in Arc.",
      });
    });

    it("should note only unavailable tabs in a block that does not note the rest", () => {
      const page = (
        <Tabs.Tabs tabs={TABS} exclude={["cpp"]} unavailable={{ python: "No." }} />
      );
      expect(notes(page)).toEqual({ python: "Not available in Python. No." });
    });
  });
});
