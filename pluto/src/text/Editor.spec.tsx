// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, Suspense } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Text } from "@/text";

const client = createTestClient();

const readStored = async (key: text.Key): Promise<text.Style> =>
  await createTestClient().textStyles.retrieve(key);

describe("Text.Editor", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const renderEditor = async (): Promise<text.Key> => {
    const { key } = await client.textStyles.create({
      name: uniqueName("style"),
      size: 20,
      weight: 600,
    });
    await act(async () => {
      render(
        <Suspense>
          <Text.Editor itemKey={key}>
            <Text.SizeField />
            <Text.WeightField />
          </Text.Editor>
        </Suspense>,
        { wrapper },
      );
    });
    // The fields stay read-only until the Core answers what the user can edit.
    await screen.findByRole("textbox", { name: "Size" });
    return key;
  };

  it.each([
    ["120", 120],
    ["121", 120],
    ["8", 8],
    ["7", 8],
  ])("should save a typed size of %s as %i", async (typed, size) => {
    const key = await renderEditor();
    const field = screen.getByRole("textbox", { name: "Size" });
    fireEvent.focus(field);
    fireEvent.change(field, { target: { value: typed } });
    fireEvent.blur(field);
    await waitFor(async () => expect((await readStored(key)).size).toBe(size));
  });

  it("should save a picked weight", async () => {
    const key = await renderEditor();
    fireEvent.click(screen.getByRole("button", { name: "Light" }));
    await waitFor(async () => expect((await readStored(key)).weight).toBe(250));
  });
});
