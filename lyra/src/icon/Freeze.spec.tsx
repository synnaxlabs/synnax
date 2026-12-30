// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Icon } from "@/icon";

const SLASH = "M3 3l18 18";

describe("Freeze", () => {
  it.each([
    ["rows", Icon.Freeze.Row, Icon.Freeze.RowOff],
    ["columns", Icon.Freeze.Col, Icon.Freeze.ColOff],
  ])("should draw a slash across the %s only when off", (_, On, Off) => {
    const paths = (Glyph: Icon.FC): (string | null)[] =>
      Array.from(render(<Glyph />).container.querySelectorAll("path"), (path) =>
        path.getAttribute("d"),
      );
    expect(paths(On)).not.toContain(SLASH);
    expect(paths(Off)).toContain(SLASH);
  });
});
