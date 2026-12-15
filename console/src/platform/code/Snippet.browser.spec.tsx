// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import { describe, expect, it } from "vitest";

import { Code } from "@/platform/code";
import { renderWithConsole } from "@/testutil";

const fontOf = (el: HTMLElement): string => getComputedStyle(el).fontFamily;

const renderBesideText = async (plain: boolean) => {
  const { getByLabelText, getByText } = await renderWithConsole(
    <>
      <Text.Text>Prose</Text.Text>
      <Code.Snippet label="Value" code={[["syi_code"]]} plain={plain} />
    </>,
  );
  return { value: fontOf(getByLabelText("Value")), text: fontOf(getByText("Prose")) };
};

describe("Code.Snippet", () => {
  it("should show code in the code font", async () => {
    const { value, text } = await renderBesideText(false);
    expect(value).not.toBe(text);
  });

  it("should show a plain value in the text font", async () => {
    const { value, text } = await renderBesideText(true);
    expect(value).toBe(text);
  });
});
