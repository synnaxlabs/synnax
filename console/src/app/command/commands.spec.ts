// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";

// The commands with keys that work only in some views.
const VIEW_COMMANDS = Command.GROUPS.filter(({ everywhere }) => everywhere !== true)
  .flatMap(({ commands }) => commands)
  .filter(({ keys }) => keys.length > 0);

describe("app/command/commands", () => {
  it("should give the keys of a view a job of that view", () => {
    const everyView = ["Tabs", "General", "Toolbars"];
    const misplaced = VIEW_COMMANDS.filter(({ job }) => everyView.includes(job));
    expect(misplaced.map(({ commandName }) => commandName)).toEqual([]);
  });

  it("should say what a person does first to use the keys of a view", () => {
    const silent = VIEW_COMMANDS.filter(({ requires }) => requires == null);
    expect(silent.map(({ commandName }) => commandName)).toEqual([]);
  });
});
