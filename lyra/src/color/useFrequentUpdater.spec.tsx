// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Color } from "@/color";

const PickRed = (): ReactElement => {
  const update = Color.useFrequentUpdater();
  return <button onClick={() => update("#FF0000")}>Pick</button>;
};

describe("useFrequentUpdater", () => {
  it("should count a color given as a hex string", () => {
    const onChange = vi.fn();
    const c = render(
      <Color.Provider value={Color.ZERO_CONTEXT_STATE} onChange={onChange}>
        <PickRed />
      </Color.Provider>,
    );
    fireEvent.click(c.getByText("Pick"));
    const { frequent } = onChange.mock.lastCall?.[0] as Color.ContextState;
    const hexes = Object.keys(frequent).map((hex) => hex.toLowerCase());
    expect(hexes).toEqual(["#ff0000"]);
  });
});
