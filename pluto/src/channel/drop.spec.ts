// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";

let next = 1;
const createChannel = (
  name: string,
  dataType: DataType = DataType.UINT8,
): Channel.Dropped => ({ key: next++, name, dataType });

describe("Channel.valueKindOf", () => {
  it.each([
    [DataType.FLOAT32, "number"],
    [DataType.UINT8, "number"],
    [DataType.STRING, "text"],
    [DataType.JSON, "text"],
    [DataType.BYTES, "text"],
    [DataType.TIMESTAMP, null],
    [DataType.UUID, null],
    [DataType.VIDEO, null],
  ])("should give the kind of a %s channel", (dataType, expected) => {
    expect(Channel.valueKindOf({ dataType })).toBe(expected);
  });
});

describe("Channel.isCommand", () => {
  it.each([
    ["vlv_cmd", true],
    ["vlv_state", false],
    ["vlv", false],
    ["_cmd", false],
  ])("should read the end of the name %s", (name, expected) => {
    expect(Channel.isCommand({ name })).toBe(expected);
  });
});

describe("Channel.pairOf", () => {
  it("should pair a command with its state, from either of them", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state");
    const pair = { base: "vlv", state, command };
    expect(Channel.pairOf(command, [command, state])).toEqual(pair);
    expect(Channel.pairOf(state, [command, state])).toEqual(pair);
  });

  it("should pair a command with the bare name when there is no state", () => {
    const command = createChannel("vlv_cmd");
    const bare = createChannel("vlv");
    const pair = { base: "vlv", state: bare, command };
    expect(Channel.pairOf(command, [bare, command])).toEqual(pair);
    expect(Channel.pairOf(bare, [bare, command])).toEqual(pair);
  });

  it("should prefer the state over the bare name", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state");
    const bare = createChannel("vlv");
    const channels = [bare, command, state];
    expect(Channel.pairOf(command, channels)?.state).toEqual(state);
    expect(Channel.pairOf(bare, channels)).toBeNull();
  });

  it("should take the bare name when the state has another data type", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state", DataType.FLOAT32);
    const bare = createChannel("vlv");
    expect(Channel.pairOf(command, [command, state, bare])?.state).toEqual(bare);
  });

  it("should pair a bare name that ends in _state", () => {
    const command = createChannel("vlv_state_cmd");
    const bare = createChannel("vlv_state");
    expect(Channel.pairOf(bare, [command, bare])).toEqual({
      base: "vlv_state",
      state: bare,
      command,
    });
  });

  it.each([
    ["two states", [createChannel("a_state"), createChannel("a")]],
    [
      "different data types",
      [createChannel("a_cmd"), createChannel("a", DataType.FLOAT32)],
    ],
    [
      "text channels",
      [
        createChannel("a_cmd", DataType.STRING),
        createChannel("a_state", DataType.STRING),
      ],
    ],
    [
      "names with nothing before the ending",
      [createChannel("_cmd"), createChannel("_state")],
    ],
    ["a command with no state", [createChannel("a_cmd"), createChannel("b_state")]],
  ])("should not pair %s", (_, channels) => {
    for (const ch of channels) expect(Channel.pairOf(ch, channels)).toBeNull();
  });
});
