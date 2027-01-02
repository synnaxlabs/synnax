// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Text } from "@/text";

const client = createTestClient();

const RED = color.construct("#E5484D");
const BLUE = color.construct("#0000FF");

const createStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
  await client.textStyles.create({
    name: uniqueName("style"),
    size: 20,
    weight: 600,
    ...style,
  });

const named = ({ key }: text.Style): text.Ref => ({ type: "named", key });

let wrapper: FC<PropsWithChildren>;
beforeAll(async () => {
  wrapper = await createAsyncSynnaxWrapper({ client });
});

describe("Text.useLook", () => {
  it("should follow the size, the weight, and the color of the style", async () => {
    const style = await createStyle({ color: { type: "fixed", value: RED } });
    const { result } = renderHook(() => Text.useLook(named(style)), { wrapper });
    await waitFor(() =>
      expect(result.current).toEqual({ size: 20, weight: 600, color: RED }),
    );
    await client.textStyles.dispatch(style.key, [
      text.set({ path: ["size"], value: 31 }),
      text.set({ path: ["weight"], value: 250 }),
      text.set({ path: ["color"], value: { type: "fixed", value: BLUE } }),
    ]);
    await waitFor(() =>
      expect(result.current).toEqual({ size: 31, weight: 250, color: BLUE }),
    );
  });

  it("should put the color of the item over the color of the style", async () => {
    const style = await createStyle({ color: { type: "fixed", value: RED } });
    const { result } = renderHook(
      () => Text.useLook(named(style), { type: "fixed", value: BLUE }),
      { wrapper },
    );
    await waitFor(() =>
      expect(result.current).toEqual({ size: 20, weight: 600, color: BLUE }),
    );
  });

  it("should take the size and the weight that the item holds", () => {
    const { result } = renderHook(
      () => Text.useLook({ type: "fixed", size: 19, weight: 500 }),
      { wrapper },
    );
    expect(result.current).toEqual({ size: 19, weight: 500 });
  });

  it("should draw as normal text while the style is not loaded", async () => {
    const style = await createStyle({ color: { type: "fixed", value: RED } });
    const seen: ReturnType<typeof Text.useLook>[] = [];
    const { result } = renderHook(
      () => {
        const look = Text.useLook(named(style));
        seen.push(look);
        return look;
      },
      { wrapper: await createAsyncSynnaxWrapper({ client: createTestClient() }) },
    );
    await waitFor(() => expect(result.current.size).toBe(20));
    expect(seen[0]).toEqual({ size: 14, weight: 400 });
  });
});

describe("Text.useRead", () => {
  it("should read a style as it is at the time of the call", async () => {
    const style = await createStyle();
    const { result } = renderHook(() => Text.useRead(), { wrapper });
    expect(result.current(named(style))).toMatchObject({ size: 20, weight: 600 });
    await client.textStyles.dispatch(
      style.key,
      text.set({ path: ["size"], value: 31 }),
    );
    expect(result.current(named(style))).toMatchObject({ size: 31, weight: 600 });
  });

  it("should read the size and the weight that the item holds", () => {
    const { result } = renderHook(() => Text.useRead(), { wrapper });
    const fixed: text.Ref = { type: "fixed", size: 19, weight: 500 };
    expect(result.current(fixed)).toMatchObject({ size: 19, weight: 500 });
  });

  it("should read nothing while the style is not loaded", async () => {
    const style = await createStyle();
    const { result } = renderHook(() => Text.useRead(), {
      wrapper: await createAsyncSynnaxWrapper({ client: createTestClient() }),
    });
    expect(result.current(named(style))).toBeUndefined();
  });
});

describe("Text.usePageProps", () => {
  it.each([
    [13, 18],
    [12, 16],
    [27, 41],
    [28, 42],
  ])("should draw %i px text on a line of %i px", (size, lineHeight) => {
    const { result } = renderHook(
      () => Text.usePageProps({ size, weight: 500, color: RED }),
      { wrapper: Theming.Provider },
    );
    expect(result.current).toEqual({
      weight: 500,
      color: RED,
      style: { fontSize: `${size}px`, lineHeight: `${lineHeight}px` },
    });
  });
});

describe("Text.Provider", () => {
  it("should draw the first text in its style at once", async () => {
    const style = await createStyle({ size: 33 });
    const other = createTestClient();
    const Synnax = await createAsyncSynnaxWrapper({ client: other });
    const sizes: number[] = [];
    const Reader = (): null => {
      sizes.push(Text.useLook(named(style)).size);
      return null;
    };
    const page = (child?: ReactElement): ReactElement => (
      <Text.Provider>{child}</Text.Provider>
    );
    const c = render(page(), { wrapper: Synnax });
    // Reads the cache of the client, and asks the Core for nothing.
    await waitFor(() => expect(other.textStyles.watch({}).getCached()).toBeDefined());
    await act(async () => c.rerender(page(<Reader />)));
    expect(sizes[0]).toBe(33);
  });
});
