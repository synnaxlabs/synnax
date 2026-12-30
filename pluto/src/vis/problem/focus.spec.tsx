// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Problem } from "@/vis/problem";

const PARTS = ["a", "b", "c"];

describe("Problem.useFocus", () => {
  const setup = () => {
    const onRender = vi.fn();
    const onCauses = vi.fn();
    const Part = ({ id }: { id: string }): ReactElement => {
      const faded = Problem.useIsFaded(id);
      onRender(id);
      return <output>{faded ? id : ""}</output>;
    };
    const Causes = (): null => {
      Problem.useCauses();
      onCauses();
      return null;
    };
    const Focus = ({ parts }: { parts: string[] | null }): null => {
      Problem.useFocus(parts == null ? null : new Set(parts));
      return null;
    };
    // The parts keep their identity, so only the focus renders them again.
    const shown = PARTS.map((id) => <Part key={id} id={id} />);
    const causes = <Causes />;
    const view = (focus?: string[] | null): ReactElement => (
      <Problem.Provider visible editable={false}>
        {shown}
        {causes}
        {focus !== undefined && <Focus parts={focus} />}
      </Problem.Provider>
    );
    const { container, rerender } = render(view());
    return {
      onCauses,
      faded: () => container.textContent,
      /** Moves the focus, and returns the parts that render for it. */
      focus: (parts?: string[] | null): string[] => {
        onRender.mockClear();
        onCauses.mockClear();
        rerender(view(parts));
        return onRender.mock.calls.map(([id]) => id);
      },
    };
  };

  it("should fade the parts outside it, and give them back when it ends", () => {
    const { focus, faded } = setup();
    expect(faded()).toBe("");
    focus(["a"]);
    expect(faded()).toBe("bc");
    focus(null);
    expect(faded()).toBe("");
    focus(["b"]);
    expect(faded()).toBe("ac");
    focus();
    expect(faded()).toBe("");
  });

  it("should render only the parts that change between two causes", () => {
    const { focus, onCauses } = setup();
    expect(focus(["a"])).toEqual(["b", "c"]);
    expect(focus(["a", "b"])).toEqual(["b"]);
    expect(focus(["b", "a"])).toEqual([]);
    expect(onCauses).not.toHaveBeenCalled();
  });

  it("should fade nothing outside of a view", () => {
    const Part = (): ReactElement => {
      Problem.useFocus(new Set(["b"]));
      return <output>{String(Problem.useIsFaded("a"))}</output>;
    };
    expect(render(<Part />).getByRole("status").textContent).toBe("false");
  });
});
