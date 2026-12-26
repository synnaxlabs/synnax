// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import { renderToString } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { Store } from "@/store";

interface Port {
  line: string;
}

type Ports = ReadonlyMap<string, Port>;

const Ports = Store.createEntries<Port>("test", (a, b) => a.line === b.line);

/** render reads the hook under a provider, and counts its renders. */
const render = <R,>(use: () => R, initial: Ports) => {
  let renders = 0;
  let setValue: (value: Ports) => void = () => {};
  const wrapper = ({ children }: PropsWithChildren): ReactElement => {
    const [value, setState] = useState(initial);
    setValue = setState;
    return <Ports.Context value={value}>{children}</Ports.Context>;
  };
  const { result } = renderHook(
    () => {
      renders++;
      return use();
    },
    { wrapper },
  );
  return {
    result,
    renders: () => renders,
    set: (value: Ports) => act(() => setValue(value)),
  };
};

describe("Store.createEntries", () => {
  describe("useEntry", () => {
    it("should return the value of the key", () => {
      const { result } = render(
        () => Ports.useEntry("a"),
        new Map([["a", { line: "p" }]]),
      );
      expect(result.current).toEqual({ line: "p" });
    });

    it("should be undefined for a key with no value", () => {
      const { result } = render(() => Ports.useEntry("b"), new Map());
      expect(result.current).toBeUndefined();
    });

    it("should be undefined when used outside a provider", () => {
      const { result } = renderHook(() => Ports.useEntry("a"));
      expect(result.current).toBeUndefined();
    });

    it("should follow a value that arrives, changes, and leaves", () => {
      const { result, set } = render(() => Ports.useEntry("a"), new Map());
      set(new Map([["a", { line: "p" }]]));
      expect(result.current).toEqual({ line: "p" });
      set(new Map([["a", { line: "q" }]]));
      expect(result.current).toEqual({ line: "q" });
      set(new Map());
      expect(result.current).toBeUndefined();
    });

    it("should not re-render when another key changes", () => {
      const a = { line: "p" };
      const { renders, set } = render(() => Ports.useEntry("a"), new Map([["a", a]]));
      const baseline = renders();
      set(
        new Map([
          ["a", a],
          ["b", { line: "q" }],
        ]),
      );
      set(new Map([["a", a]]));
      expect(renders()).toBe(baseline);
    });

    it("should keep the identity of an equal value, beside one that changes", () => {
      const a = { line: "p" };
      const { result, renders, set } = render(
        () => Ports.useEntry("a"),
        new Map([["a", a]]),
      );
      const baseline = renders();
      set(
        new Map([
          ["a", { line: "p" }],
          ["b", { line: "q" }],
        ]),
      );
      expect(result.current).toBe(a);
      expect(renders()).toBe(baseline);
    });

    it("should render the value on the server", () => {
      const Line = (): ReactElement => <p>{Ports.useEntry("a")?.line}</p>;
      const html = renderToString(
        <Ports.Context value={new Map([["a", { line: "p" }]])}>
          <Line />
        </Ports.Context>,
      );
      expect(html).toBe("<p>p</p>");
    });
  });

  describe("useEntries", () => {
    it("should follow a change of any key", () => {
      const { result, set } = render(() => Ports.useEntries(), new Map());
      const next: Ports = new Map([["b", { line: "q" }]]);
      set(next);
      expect(result.current).toEqual(next);
    });

    it("should keep its identity when every value is equal", () => {
      const first: Ports = new Map([["a", { line: "p" }]]);
      const { result, set } = render(() => Ports.useEntries(), first);
      set(new Map([["a", { line: "p" }]]));
      expect(result.current).toBe(first);
    });
  });

  it("should not read the map of another", () => {
    const Other = Store.createEntries<Port>("other");
    const { result } = renderHook(() => Other.useEntry("a"), {
      wrapper: ({ children }: PropsWithChildren) => (
        <Ports.Context value={new Map([["a", { line: "p" }]])}>
          {children}
        </Ports.Context>
      ),
    });
    expect(result.current).toBeUndefined();
  });
});
