// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as clientColor, enumeration } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Options } from "@/vis/options";

const client = createTestClient();
const remote = createTestClient();

describe("Options.use", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  it("should return no states for a node that names no enumeration", () => {
    const { result } = renderHook(() => Options.use(undefined), { wrapper });
    expect(result.current).toEqual({ states: [], loading: false });
  });

  it("should load until the Core answers", async () => {
    const key = uuid.create();
    const { result } = renderHook(() => Options.use(key), { wrapper });
    expect(result.current).toEqual({ states: [], loading: true });
    await waitFor(() => expect(result.current).toEqual({ states: [], loading: false }));
  });

  it("should return the entries of the enumeration", async () => {
    const created = await client.enumerations.create({
      name: `options-${id.create()}`,
      entries: [
        { key: "off", value: 0, name: "Off" },
        {
          key: "on",
          value: 1,
          name: "On",
          abnormal: true,
          color: { type: "fixed", value: color.construct("#FF0000") },
        },
      ],
    });
    const { result } = renderHook(() => Options.use(created.key), { wrapper });
    await waitFor(() =>
      expect(result.current.states).toEqual([
        { key: "off", name: "Off", value: 0, abnormal: false, color: undefined },
        {
          key: "on",
          name: "On",
          value: 1,
          abnormal: true,
          color: color.construct("#FF0000"),
        },
      ]),
    );
    expect(result.current.loading).toBe(false);
    await act(async () => {
      await remote.enumerations.retrieve(created.key);
      await remote.enumerations.dispatch(
        created.key,
        enumeration.set({ path: ["entries", "on", "name"], value: "Running" }),
      );
    });
    await waitFor(() => expect(result.current.states[1].name).toBe("Running"));
  });

  it("should follow the value of the named color of an entry", async () => {
    const named = await remote.colors.create({ name: id.create(), light: "#123456" });
    const created = await client.enumerations.create({
      name: `options-${id.create()}`,
      entries: [
        { key: "off", value: 0, name: "Off" },
        { key: "on", value: 1, name: "On", color: { type: "named", key: named.key } },
      ],
    });
    const { result } = renderHook(() => Options.use(created.key), { wrapper });
    const colors = () => result.current.states.map((s) => s.color);
    await waitFor(() =>
      expect(colors()).toEqual([undefined, color.construct("#123456")]),
    );
    const value = color.construct("#654321");
    await act(async () => {
      await remote.colors.dispatch(
        named.key,
        clientColor.set({ path: ["light"], value }),
      );
    });
    await waitFor(() => expect(colors()).toEqual([undefined, value]));
  });
});

describe("Options.optionName", () => {
  it.each([
    ["its name", { name: "Open", value: 1 }, "Open"],
    ["its value when it has no name", { name: "", value: 2 }, "Option 2"],
  ])("should show a state by %s", (_, state, expected) => {
    expect(Options.optionName(state)).toBe(expected);
  });
});

describe("Options.hasColors", () => {
  const RED = color.construct("#FF0000");

  it.each([
    ["no states", [], false],
    ["states with no color", [{}, { color: undefined }], false],
    ["one state with a color", [{}, { color: RED }], true],
  ])("should tell for %s", (_, states, expected) => {
    expect(Options.hasColors(states)).toBe(expected);
  });
});
