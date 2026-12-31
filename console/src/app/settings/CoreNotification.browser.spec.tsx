// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Settings } from "@/app/settings";
import { License } from "@/feature/license";
import { Notifications } from "@/platform/notifications";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { Version } from "@/platform/version";
import { Session } from "@/session";

const client = createTestClient();

const Harness = ({ crude }: { crude: status.Crude }): ReactElement => {
  const add = Status.useAdder();
  return (
    <>
      <button onClick={() => add(crude)}>add</button>
      <Notifications.Feed notifications={Settings.NOTIFICATIONS} />
    </>
  );
};

const renderNotice = async (key: string) => {
  const { key: panelKey, project } = await createServerPanel(client, {
    variant: "leaf",
    tabs: [{ variant: "view", key: uuid.create(), type: "other" }],
  });
  if (project == null) throw new Error("expected a project");
  const { wrapper, store } = await createPanelWrapper({ client, project, panelKey });
  await primePanel(wrapper, panelKey);
  render(
    <Harness crude={{ key, variant: "info", message: "Core v9.9.9 available" }} />,
    {
      wrapper,
    },
  );
  fireEvent.click(screen.getByText("add"));
  await screen.findByText("Core v9.9.9 available");
  return { store, project };
};

describe("Settings.NOTIFICATIONS", () => {
  it.each([
    [
      "an update that the Core can install",
      Version.CORE_UPDATE_KEY_PREFIX,
      "Update",
      Settings.SERVICE_SECTION,
    ],
    [
      "a version that the Core refuses",
      Version.CORE_REFUSED_KEY_PREFIX,
      "Open settings",
      Settings.SERVICE_SECTION,
    ],
    [
      "a license that expires",
      License.EXPIRY_KEY_PREFIX,
      "Open license",
      Settings.LICENSE_SECTION,
    ],
  ])(
    "should open its page from the notice of %s",
    async (_, keyPrefix, name, section) => {
      const { store, project } = await renderNotice(`${keyPrefix}-v9.9.9`);
      fireEvent.click(screen.getByRole("button", { name }));
      const { key: owner } = await client.users.current.retrieve();
      await waitFor(async () => {
        const drafts = await client.panels.retrieve({
          projects: [project],
          owners: [owner],
        });
        expect(drafts).toHaveLength(1);
        expect(drafts[0].root).toMatchObject({ tabs: [{ type: "settings" }] });
      });
      const { windows } = store.getState()[Session.Nav.SLICE_NAME];
      expect(Object.values(windows).map(({ settings }) => settings.section)).toEqual([
        section,
      ]);
    },
  );

  it("should offer the button only while a project is open", async () => {
    const { store, project } = await renderNotice(
      `${Version.CORE_UPDATE_KEY_PREFIX}-v9.9.9`,
    );
    act(() => {
      store.dispatch(Session.Project.clearSelected());
    });
    expect(screen.getByText("Core v9.9.9 available")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Update" })).toBeNull();
    act(() => {
      store.dispatch(Session.Project.select(project));
    });
    expect(screen.getByRole("button", { name: "Update" })).toBeTruthy();
  });

  it("should offer no button on another notice", async () => {
    await renderNotice("coreUpdate-v9.9.9");
    expect(
      screen.queryByRole("button", { name: /^(Update|Open settings)$/ }),
    ).toBeNull();
  });
});
