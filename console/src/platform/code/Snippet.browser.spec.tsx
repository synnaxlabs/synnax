// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Code } from "@/platform/code";
import { renderWithConsole } from "@/testutil";

const fontOf = (el: HTMLElement): string => getComputedStyle(el).fontFamily;

describe("Code.Snippet", () => {
  it("should show code in the code font", async () => {
    const { getByLabelText } = await renderWithConsole(
      <Code.Snippet label="Command" code={[["pnpm install"]]} />,
    );
    expect(fontOf(getByLabelText("Command"))).not.toBe(fontOf(document.body));
  });

  it("should show a plain value in the text font", async () => {
    const { getByLabelText } = await renderWithConsole(
      <Code.Snippet label="Invite code" code={[["syi_code"]]} plain />,
    );
    expect(fontOf(getByLabelText("Invite code"))).toBe(fontOf(document.body));
  });
});
