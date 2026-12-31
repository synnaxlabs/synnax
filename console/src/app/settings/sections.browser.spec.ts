// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";
import { renderSettings } from "@/app/settings/testutil";

describe("Settings sections", () => {
  it("should list the commands in the Keyboard shortcuts section", async () => {
    const undo = Command.COMMANDS.find(({ key }) => key === Shortcut.UNDO_COMMAND);
    assertDefined(undo);
    await renderSettings();
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Keyboard shortcuts" }),
    );
    expect(
      await screen.findByRole("button", {
        name: `Change the keys of ${undo.commandName}`,
      }),
    ).toBeTruthy();
  });
});
