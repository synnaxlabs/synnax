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
): Channel.Dropped => ({ key: next++, handle: name, name, dataType });

describe("Channel.dropEntriesOf", () => {
  it.each([
    [DataType.FLOAT32, "number"],
    [DataType.UINT8, "number"],
    [DataType.STRING, "text"],
    [DataType.JSON, "text"],
    [DataType.BYTES, "text"],
  ])("should give the kind of a %s channel", (dataType, kind) => {
    const state = createChannel("a", dataType);
    expect(Channel.dropEntriesOf([state])).toEqual([{ name: "a", kind, state }]);
  });

  it.each([DataType.TIMESTAMP, DataType.UUID, DataType.VIDEO])(
    "should leave out a %s channel",
    (dataType) => {
      const [a, b] = [createChannel("a", dataType), createChannel("b")];
      expect(Channel.dropEntriesOf([a, b])).toMatchObject([{ name: "b" }]);
    },
  );

  it.each([
    ["vlv_cmd", "command"],
    ["vlv_state", "state"],
    ["vlv", "state"],
    ["_cmd", "state"],
  ])("should read the end of the name %s", (name, slot) => {
    const ch = createChannel(name);
    expect(Channel.dropEntriesOf([ch])).toEqual([{ name, kind: "number", [slot]: ch }]);
  });

  it("should pair a command with its state, in either order", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state");
    const pair = { name: "vlv", kind: "number", state, command };
    expect(Channel.dropEntriesOf([command, state])).toEqual([pair]);
    expect(Channel.dropEntriesOf([state, command])).toEqual([pair]);
  });

  it("should pair a command with the bare name when there is no state", () => {
    const command = createChannel("vlv_cmd");
    const bare = createChannel("vlv");
    const pair = { name: "vlv", kind: "number", state: bare, command };
    expect(Channel.dropEntriesOf([bare, command])).toEqual([pair]);
    expect(Channel.dropEntriesOf([command, bare])).toEqual([pair]);
  });

  it("should prefer the state over the bare name", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state");
    const bare = createChannel("vlv");
    expect(Channel.dropEntriesOf([bare, command, state])).toEqual([
      { name: "vlv", kind: "number", state: bare },
      { name: "vlv", kind: "number", state, command },
    ]);
  });

  it("should take the bare name when the state has another data type", () => {
    const command = createChannel("vlv_cmd");
    const state = createChannel("vlv_state", DataType.FLOAT32);
    const bare = createChannel("vlv");
    expect(Channel.dropEntriesOf([command, state, bare])).toMatchObject([
      { state: bare, command },
      { state },
    ]);
  });

  it("should pair a bare name that ends in _state", () => {
    const command = createChannel("vlv_state_cmd");
    const bare = createChannel("vlv_state");
    expect(Channel.dropEntriesOf([command, bare])).toEqual([
      { name: "vlv_state", kind: "number", state: bare, command },
    ]);
  });

  it("should put a channel that fits two pairs in the first one only", () => {
    const state = createChannel("vlv_state");
    const command = createChannel("vlv_cmd");
    const other = createChannel("vlv_state_cmd");
    expect(Channel.dropEntriesOf([state, command, other])).toEqual([
      { name: "vlv", kind: "number", state, command },
      { name: "vlv_state_cmd", kind: "number", command: other },
    ]);
  });

  it("should keep the order, with a pair at its first channel and no repeat", () => {
    const [a, state, b, command] = ["a", "vlv_state", "b", "vlv_cmd"].map((name) =>
      createChannel(name),
    );
    const names = Channel.dropEntriesOf([a, state, b, command, a]).map((e) => e.name);
    expect(names).toEqual(["a", "vlv", "b"]);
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
    expect(Channel.dropEntriesOf(channels)).toHaveLength(channels.length);
  });
});
