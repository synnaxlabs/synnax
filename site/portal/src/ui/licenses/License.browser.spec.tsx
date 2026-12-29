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

import { activationOf, HASH_A, LICENSE, NOW } from "@/server/license/testutil";
import { Licenses } from "@/ui/licenses";

describe("License", () => {
  afterEach(cleanup);

  it("should open a named menu of actions on a machine", async () => {
    render(
      <Licenses.License
        license={LICENSE}
        organization={{ key: LICENSE.organization, name: "Acme", kind: "team" }}
        activations={[activationOf([HASH_A])]}
        events={[]}
        actors={{}}
        staff={false}
        admin
        now={NOW}
      />,
    );
    const trigger = screen.getByRole("button", { name: "Machine actions" });
    expect(trigger.getAttribute("aria-haspopup")).toBe("menu");
    fireEvent.click(trigger);
    const menu = await screen.findByRole("menu", { name: "Machine actions" });
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map((i) => i.textContent)).toEqual([
      "Download license key",
      "Rename",
      "Release seat",
    ]);
  });
});
