// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import { planChannelNames, renderInTaskFormWithClient } from "@/platform/task/testutil";

const client = createTestClient();

const path = deep.path<{ config: { channel: number } }>();

const schema = z.looseObject({ project: project.keyZ.optional() });

const Harness = ({ initial }: { initial: string }): ReactElement => {
  const [value, setValue] = useState(initial);
  return (
    <Task.NewChannelNameField
      path={path.config.channel}
      value={value}
      onChange={setValue}
    />
  );
};

const renderField = async (
  initial: string,
  values: Record<string, unknown> = {},
): Promise<HTMLElement> => {
  await renderInTaskFormWithClient(<Harness initial={initial} />, {
    client,
    values: { config: { channel: 0 }, ...values },
    schema,
  });
  return await screen.findByLabelText("Channel name");
};

const type = (input: HTMLElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
};

describe("NewChannelNameField", () => {
  it("should say when a deploy numbers the typed name", async () => {
    const key = planChannelNames(client, [[path.config.channel, "tank_2"]]);
    const input = await renderField("tank", { key });
    expect(await screen.findByText("Saves as tank_2")).toBeTruthy();
    type(input, "oil");
    await waitFor(() => expect(screen.queryByText("Saves as tank_2")).toBeNull());
    type(input, "Tank");
    expect(await screen.findByText("Saves as tank_2")).toBeTruthy();
  });

  it("should say what a deploy saves a name that is no handle as", async () => {
    const key = planChannelNames(client, [[path.config.channel, "pressure_bar_2"]]);
    const input = await renderField("Pressure (bar)", { key });
    expect(await screen.findByText("Saves as pressure_bar_2")).toBeTruthy();
    type(input, "Pressure (bar).");
    await waitFor(() => expect(screen.queryByText(/^Saves as/)).toBeNull());
  });

  it("should name no new folder before the Core says where its text leads", async () => {
    const input = await renderField("");
    type(input, "Fuel tank.level");
    expect(screen.queryByText(/^Creates folder/)).toBeNull();
    type(input, "fuel.level");
    expect(await screen.findByText("Creates folder fuel")).toBeTruthy();
  });

  it("should show the default name while the user typed none", async () => {
    const key = planChannelNames(client, [[path.config.channel, "daq_AIN0"]]);
    const input = await renderField("", { key });
    await waitFor(() => expect(input.getAttribute("placeholder")).toBe("daq_AIN0"));
  });

  it("should say which folder a deploy creates", async () => {
    const home = await client.projects.create({ name: uniqueName("home") });
    const folder = await client.groups.create({
      name: uniqueName("engine"),
      scope: "channel",
      parent: project.resourceID(home.key),
    });
    const input = await renderField("tank", { project: home.key });
    type(input, `${folder.handle}.purge.tank`);
    expect(
      await screen.findByText(`Creates folder ${folder.handle}.purge`),
    ).toBeTruthy();
    type(input, `${folder.handle.toUpperCase()}.tank`);
    await waitFor(() => expect(screen.queryByText(/^Creates folder/)).toBeNull());
  });

  it("should find a folder by the handle that the Core makes of its text", async () => {
    const suffix = uniqueName("tank").toLowerCase();
    const folder = await client.groups.create({
      name: `Fuel ${suffix}`,
      scope: "channel",
    });
    const key = planChannelNames(client, [
      [path.config.channel, `${folder.handle}.level`],
    ]);
    const input = await renderField("", { key });
    type(input, `Fuel ${suffix}.level`);
    await waitFor(() => expect(screen.queryByText(/^Creates folder/)).toBeNull());
    type(input, `oil.level`);
    expect(await screen.findByText("Creates folder oil")).toBeTruthy();
  });

  it("should offer the folders of the project and of the Core, not another project's", async () => {
    const [home, other] = await Promise.all(
      ["home", "other"].map((name) =>
        client.projects.create({ name: uniqueName(name) }),
      ),
    );
    const prefix = uniqueName("folder").toLowerCase();
    await Promise.all(
      [
        { name: `${prefix}_own`, parent: project.resourceID(home.key) },
        { name: `${prefix}_shared` },
        { name: `${prefix}_foreign`, parent: project.resourceID(other.key) },
      ].map((folder) => client.groups.create({ ...folder, scope: "channel" })),
    );
    const input = await renderField("", { project: home.key });
    input.focus();
    type(input, prefix);
    expect(await screen.findByRole("option", { name: `${prefix}_own` })).toBeTruthy();
    expect(screen.getByRole("option", { name: `${prefix}_shared` })).toBeTruthy();
    expect(screen.queryByRole("option", { name: `${prefix}_foreign` })).toBeNull();
  });
});
