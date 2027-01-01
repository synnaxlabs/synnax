// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, project, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { Group } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Handle } from "@/platform/handle";
import { createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

const createGroup = async (name: string, parent: resource.ID): Promise<group.Group> =>
  await client.groups.create({ name, scope: "project", parent });

const renderPath = async (record: Handle.GroupedPathProps["record"]): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  await renderSuspended(<Handle.GroupedPath record={record} />, { wrapper });
};

describe("Handle.GroupedPath", () => {
  it("should show the handle of a record in no folder", async () => {
    await renderPath({ handle: "pump" });
    expect(await screen.findByRole("button", { name: "pump" })).toBeTruthy();
  });

  it("should put the handle of each folder above it before the handle", async () => {
    const { key } = await client.projects.create({ name: `Fridge ${uuid.create()}` });
    const outer = await createGroup("Cooling bay", project.resourceID(key));
    const inner = await createGroup("Top shelf", group.resourceID(outer.key));
    await renderPath({ handle: "temps", group: inner.key });
    await screen.findByRole("button", { name: "cooling_bay.top_shelf.temps" });
    await client.groups.rename(outer.key, "Warm bay");
    await screen.findByRole("button", { name: "warm_bay.top_shelf.temps" });
  });

  it("should show nothing when a folder above it cannot be read", async () => {
    const key = uuid.create();
    const Read = (): ReactElement => (
      <span>{`read ${Group.useResultAncestors({ keys: [key] }).variant}`}</span>
    );
    const { wrapper } = await createConsoleWrapper({ client });
    await renderSuspended(
      <>
        <Handle.GroupedPath record={{ handle: "temps", group: key }} />
        <Read />
      </>,
      { wrapper },
    );
    await screen.findByText(/^read (success|error)$/);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("should start its text on the line of the text above it", async () => {
    await renderPath({ handle: "pump" });
    const button = await screen.findByRole("button", { name: "pump" });
    expect(computed(button, "margin-left")).toBe(
      `-${computed(button, "padding-left")}`,
    );
  });

  it("should show its text in gray until hover", async () => {
    await renderPath({ handle: "pump" });
    const text = await screen.findByText("pump");
    expect(computed(text, "color")).toBe(resolve("var(--pluto-gray-l9)"));
    await userEvent.hover(text);
    await waitFor(() =>
      expect(computed(text, "color")).toBe(resolve("var(--pluto-text-color)")),
    );
  });

  it("should show its icon only on hover", async () => {
    await renderPath({ handle: "pump" });
    const button = await screen.findByRole("button", { name: "pump" });
    const icon = button.querySelector("svg");
    if (icon == null) throw new Error("the path has no icon");
    expect(computed(icon, "opacity")).toBe("0");
    await userEvent.hover(button);
    await waitFor(() => expect(computed(icon, "opacity")).toBe("1"));
  });
});
