// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Settings } from "@/app/settings";
import { Core } from "@/feature/core";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { Session } from "@/session";

const client = createTestClient();

const OpenSection = () => (
  <p>{`Section: ${Session.Nav.useSelectSection("settings")}`}</p>
);

describe("Settings.AccountItems", () => {
  it("should open the Settings tab at the section of the item", async () => {
    const { key: me } = await client.users.current.retrieve();
    const { key: panelKey, project } = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: uuid.create(), type: "other" }],
    });
    if (project == null) throw new Error("expected a project");
    const { wrapper } = await createPanelWrapper({ client, project, panelKey });
    await primePanel(wrapper, panelKey);
    render(
      <>
        <Core.Badge accountItems={<Settings.AccountItems />} />
        <OpenSection />
      </>,
      { wrapper },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Account menu" }));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Keyboard shortcuts" }),
    );
    expect(await screen.findByText("Section: keyboard")).toBeTruthy();
    await waitFor(async () => {
      const drafts = await client.panels.retrieve({
        projects: [project],
        owners: [me],
      });
      expect(drafts.map(({ name }) => name)).toEqual(["Settings"]);
    });
  });
});
