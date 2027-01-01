// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Shell } from "@/ui/shell";

const PERSONAL: Shell.ScopeOption = {
  key: "personal",
  name: "Ada Lovelace",
  kind: "personal",
};
const TEAM: Shell.ScopeOption = { key: "team", name: "Acme", kind: "team" };

describe("Scope", () => {
  afterEach(cleanup);

  it("should name its dialog and the list of scopes in it", async () => {
    render(<Shell.Scope options={[PERSONAL, TEAM]} selected={PERSONAL} />);
    fireEvent.click(screen.getByRole("button", { name: "Switch scope" }));
    const dialog = await screen.findByRole("dialog", { name: "Switch scope" });
    const list = within(dialog).getByRole("listbox", { name: "Scopes" });
    expect(within(list).getAllByRole("option")).toHaveLength(2);
  });
});
