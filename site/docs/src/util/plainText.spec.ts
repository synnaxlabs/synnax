// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { fromMDX } from "@/util/plainText";

describe("fromMDX", () => {
  it("should keep the key names of a shortcut", async () => {
    expect(await fromMDX('Press <Keys keys="Mod+P" /> to search.')).toBe(
      "Press Ctrl+P (Cmd+P on macOS) to search.",
    );
  });

  it("should keep a shortcut that wraps over two lines", async () => {
    expect(await fromMDX('Press <Keys\nkeys="Enter" />, then wait.')).toBe(
      "Press Enter, then wait.",
    );
  });

  it.each([
    '<Keys level="small" keys="Mod+K" />',
    '<Keys keys="Mod+K" level="small" />',
    "<Keys keys='Mod+K' />",
    '<Keys keys={"Mod+K"} />',
  ])("should keep the key names of %s", async (tag) => {
    expect(await fromMDX(`Press ${tag} to search.`)).toBe(
      "Press Ctrl+K (Cmd+K on macOS) to search.",
    );
  });

  it("should keep a key that is a quote", async () => {
    expect(await fromMDX(`Press <Keys keys="Mod+'" /> to snap.`)).toBe(
      "Press Ctrl+' (Cmd+' on macOS) to snap.",
    );
  });

  it("should drop imports, exports, and other components", async () => {
    const page = `import { Icon } from "@synnaxlabs/lyra/icon";
export const components = mdxOverrides;

Click <Icon.Add /> to **add** a tab.

<Note.Note variant="info">Hidden.</Note.Note>`;
    expect(await fromMDX(page)).toBe("Click to add a tab.");
  });
});
