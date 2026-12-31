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

describe("app/command/commands", () => {
  it("should give the keys of a view a job of that view", () => {
    const everyView = ["Tabs", "General", "Toolbars"];
    const misplaced = Command.GROUPS.filter(({ everywhere }) => everywhere !== true)
      .flatMap(({ commands }) => commands)
      .filter(({ keys, job }) => keys.length > 0 && everyView.includes(job))
      .map(({ commandName }) => commandName);
    expect(misplaced).toEqual([]);
  });

  it("should say what a person does first for the keys that need it, and no others", () => {
    // The window provides each command that has a handler, and those of these two jobs.
    const everyView = ["General", "Toolbars"];
    const wrong = Command.COMMANDS.filter(({ keys }) => keys.length > 0)
      .filter(
        ({ Handler, job, requires }) =>
          (requires == null) !== (Handler != null || everyView.includes(job)),
      )
      .map(({ commandName }) => commandName);
    expect(wrong).toEqual([]);
  });
});
