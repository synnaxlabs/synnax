// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { activationOf, HASH_A, LICENSE, NOW } from "@/server/license/testutil";
import { Licenses } from "@/ui/licenses";

describe("License", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  const renderLicense = (staff: boolean, license = LICENSE): void => {
    render(
      <Licenses.License
        license={license}
        organization={{ key: LICENSE.organization, name: "Acme", kind: "team" }}
        activations={[activationOf([HASH_A])]}
        events={[]}
        actors={{}}
        staff={staff}
        admin
        now={NOW}
      />,
    );
  };

  const failRequests = (): void => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      Response.json({ error: "No signing key" }, { status: 500 }),
    );
  };

  it("should open a named menu of actions on a machine", async () => {
    renderLicense(false);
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

  it("should show why a machine's license key could not be downloaded", async () => {
    failRequests();
    renderLicense(false);
    fireEvent.click(screen.getByRole("button", { name: "Machine actions" }));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Download license key" }),
    );
    expect((await screen.findByText("No signing key")).className).toContain(
      "lyra--status-error",
    );
  });

  it("should show staff why a floating license key could not be made", async () => {
    failRequests();
    renderLicense(true);
    fireEvent.click(screen.getByRole("button", { name: /Floating license key/ }));
    expect((await screen.findByText("No signing key")).className).toContain(
      "lyra--status-error",
    );
  });

  describe("Desktop license", () => {
    const DESKTOP = { ...LICENSE, edition: "desktop" as const };

    it("should not offer staff the actions only an enterprise license takes", () => {
      renderLicense(true, DESKTOP);
      expect(screen.queryByText("Activate a machine")).toBeNull();
      expect(screen.queryByRole("button", { name: /Edit/ })).toBeNull();
      expect(screen.queryByRole("button", { name: /Floating license key/ })).toBeNull();
      expect(screen.getByRole("button", { name: /Revoke/ })).toBeTruthy();
    });

    it("should offer only a rename on a machine", async () => {
      renderLicense(false, DESKTOP);
      fireEvent.click(screen.getByRole("button", { name: "Machine actions" }));
      const menu = await screen.findByRole("menu", { name: "Machine actions" });
      const items = within(menu).getAllByRole("menuitem");
      expect(items.map((i) => i.textContent)).toEqual(["Rename"]);
    });
  });
});
