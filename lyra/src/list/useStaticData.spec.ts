// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { List } from "@/list";

interface TestItem {
  key: string;
  name: string;
  category: string;
  value: number;
}

const mockData: TestItem[] = [
  { key: "1", name: "Apple", category: "fruit", value: 10 },
  { key: "2", name: "Banana", category: "fruit", value: 5 },
  { key: "3", name: "Carrot", category: "vegetable", value: 8 },
  { key: "4", name: "Broccoli", category: "vegetable", value: 12 },
  { key: "5", name: "Apricot", category: "fruit", value: 7 },
];

describe("useStaticData", () => {
  describe("basic functionality", () => {
    it("should return all data keys initially", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      expect(result.current.data).toEqual(["1", "2", "3", "4", "5"]);
    });

    it("should return empty array for empty data", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: [] }),
      );

      expect(result.current.data).toEqual([]);
    });

    it("should provide getItem function that retrieves items by key", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      expect(result.current.getItem("1")).toEqual({
        key: "1",
        name: "Apple",
        category: "fruit",
        value: 10,
      });
      expect(result.current.getItem("3")).toEqual({
        key: "3",
        name: "Carrot",
        category: "vegetable",
        value: 8,
      });
      expect(result.current.getItem("nonexistent")).toBeUndefined();
    });
  });

  describe("search functionality", () => {
    it("should filter data based on search term", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      act(() => {
        result.current.search("Apple");
      });

      expect(result.current.data).toEqual(["1"]);
    });

    it("should perform fuzzy search", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );
      act(() => {
        result.current.search("Ap");
      });

      expect(result.current.data).toContain("5");
      expect(result.current.data).toContain("1");
    });

    it("should return all items when search term is empty", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      act(() => {
        result.current.search("");
      });

      expect(result.current.data).toEqual(["1", "2", "3", "4", "5"]);
    });

    it("should return empty results for non-matching search term", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      act(() => {
        result.current.search("xyz123");
      });

      expect(result.current.data).toEqual([]);
    });

    it("should search across multiple fields", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );
      act(() => {
        result.current.search("vegetable");
      });
      expect(result.current.data).toContain("3");
      expect(result.current.data).toContain("4");
    });
  });

  describe("filter functionality", () => {
    it("should apply custom filter function", () => {
      const filter = (item: TestItem) => item.category === "fruit";

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, filter }),
      );

      expect(result.current.data).toEqual(["1", "2", "5"]);
    });

    it("should apply a filter on a value", () => {
      const filter = (item: TestItem) => item.value > 8;

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, filter }),
      );

      expect(result.current.data).toEqual(["1", "4"]);
    });

    it("should combine search and filter", () => {
      const filter = (item: TestItem) => item.category === "fruit";

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, filter }),
      );

      act(() => {
        result.current.search("A");
      });

      expect(result.current.data).toContain("1");
      expect(result.current.data).toContain("5");
      expect(result.current.data).not.toContain("3");
    });
  });

  describe("sorting functionality", () => {
    it("should sort data using the provided comparator", () => {
      const sortByName = compare.by((v: TestItem) => v.name);

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, sort: sortByName }),
      );

      expect(result.current.data).toEqual(["1", "5", "2", "4", "3"]);
    });

    it("should sort by value in descending order", () => {
      const sortByValueDesc = (a: TestItem, b: TestItem) => b.value - a.value;

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, sort: sortByValueDesc }),
      );

      expect(result.current.data).toEqual(["4", "1", "3", "5", "2"]);
    });

    it("should keep the sort between equal matches of a search", () => {
      const sort = (a: TestItem, b: TestItem) => b.value - a.value;
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData, sort }),
      );
      act(() => {
        result.current.search("Ap");
      });
      expect(result.current.data).toEqual(["1", "5"]);
      act(() => {
        result.current.search("fruit");
      });
      expect(result.current.data).toEqual(["1", "5", "2"]);
    });

    it("should keep every item for a term with no words", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );
      act(() => {
        result.current.search(" ");
      });
      expect(result.current.data).toEqual(mockData.map(({ key }) => key));
    });

    it("should put the closest match of a search before the sort order", () => {
      const data = [
        { key: "calculated", name: "Create calculated channel" },
        { key: "plain", name: "Create channel" },
      ];
      const sort = compare.by((v: (typeof data)[number]) => v.name);
      const { result } = renderHook(() => List.useStaticData({ data, sort }));
      expect(result.current.data).toEqual(["calculated", "plain"]);
      act(() => {
        result.current.search("Create channel");
      });
      expect(result.current.data).toEqual(["plain", "calculated"]);
      act(() => {
        result.current.search("");
      });
      expect(result.current.data).toEqual(["calculated", "plain"]);
    });

    describe("texts", () => {
      interface Command {
        key: string;
        name: string;
        aliases: string[];
      }
      const COMMANDS: Command[] = [
        { key: "theme_dark", name: "Change theme", aliases: ["toggle", "exit"] },
        { key: "labels", name: "Edit labels", aliases: ["tags"] },
        { key: "toolbar", name: "Toggle channel toolbar", aliases: ["sidebar"] },
      ];
      const texts = ({ name, aliases }: Command): [string, ...string[]] => [
        name,
        ...aliases,
      ];
      const find = (term: string): string[] => {
        const { result } = renderHook(() =>
          List.useStaticData<string, Command>({ data: COMMANDS, texts }),
        );
        act(() => result.current.search(term));
        return result.current.data;
      };

      it("should put a match on the name before a match on another text", () => {
        expect(find("toggle")).toEqual(["toolbar", "theme_dark"]);
      });

      it("should put the start of a name before a match on another text", () => {
        expect(find("t")).toEqual(["theme_dark", "toolbar", "labels"]);
      });

      it("should rank names as if the items had no other texts", () => {
        const data: Command[] = [
          { key: "align", name: "Align center", aliases: [] },
          { key: "channel", name: "Create channel", aliases: ["new", "tag", "signal"] },
          { key: "calculated", name: "Create calculated channel", aliases: ["new"] },
        ];
        const { result } = renderHook(() => {
          const named = List.useStaticData<string, Command>({ data, texts });
          const plain = List.useStaticData({
            data: data.map(({ key, name }) => ({ key, name })),
          });
          return { named, plain };
        });
        for (const term of ["c", "ch", "create", "create channel"]) {
          act(() => {
            result.current.named.search(term);
            result.current.plain.search(term);
          });
          expect(result.current.named.data).toEqual(result.current.plain.data);
        }
      });

      it("should keep the order of the data between matches on another text", () => {
        const data: Command[] = [
          { key: "arc", name: "Create Arc", aliases: ["new", "sequence", "script"] },
          { key: "log", name: "Create log", aliases: ["new"] },
          { key: "table", name: "Create table", aliases: ["new", "grid"] },
        ];
        const { result } = renderHook(() =>
          List.useStaticData<string, Command>({ data, texts }),
        );
        act(() => result.current.search("new"));
        expect(result.current.data).toEqual(["arc", "log", "table"]);
      });

      it("should put an exact other text before a name with a typo", () => {
        expect(find("exit")).toEqual(["theme_dark", "labels"]);
      });

      it("should put a name with a typo before another text with one", () => {
        expect(find("toggles")).toEqual(["toolbar", "theme_dark"]);
      });

      it("should put a name first when no item matches the whole term", () => {
        expect(find("exit toolbar")).toEqual(["toolbar", "labels", "theme_dark"]);
      });

      it("should match a term across the name and another text", () => {
        expect(find("toggle theme")).toEqual(["theme_dark"]);
      });

      it("should not search a field that texts leaves out", () => {
        expect(find("dark")).toEqual([]);
      });
    });

    it("should combine filter and sort", () => {
      const filter = (item: TestItem) => item.category === "fruit";
      const sortByValue = (a: TestItem, b: TestItem) => a.value - b.value;

      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({
          data: mockData,
          filter,
          sort: sortByValue,
        }),
      );

      expect(result.current.data).toEqual(["2", "5", "1"]);
    });

    it("should work without sorting function", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      expect(result.current.data).toEqual(["1", "2", "3", "4", "5"]);
    });
  });

  describe("edge cases", () => {
    it("should handle data updates", () => {
      const { result, rerender } = renderHook(
        ({ data }: List.UseStaticDataParams<string, TestItem>) =>
          List.useStaticData<string, TestItem>({ data }),
        { initialProps: { data: mockData.slice(0, 2) } },
      );

      expect(result.current.data).toEqual(["1", "2"]);

      rerender({ data: mockData });

      expect(result.current.data).toEqual(["1", "2", "3", "4", "5"]);
    });

    it("should handle search with single character", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      act(() => {
        result.current.search("A");
      });

      expect(result.current.data.length).toBeGreaterThan(0);
      expect(result.current.data).toContain("1");
    });

    it("should maintain getItem functionality after search", () => {
      const { result } = renderHook(() =>
        List.useStaticData<string, TestItem>({ data: mockData }),
      );

      act(() => {
        result.current.search("Apple");
      });

      expect(result.current.getItem("1")).toBeDefined();
      expect(result.current.getItem("2")).toBeDefined();
    });
  });
});
