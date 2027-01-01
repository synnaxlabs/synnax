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
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import { planChannelNames, renderInTaskFormWithClient } from "@/platform/task/testutil";

const client = createTestClient();

const path = deep.path<{ config: { channel: number; name: string } }>();

const schema = z.looseObject({ project: project.keyZ.optional() });

const Harness = ({ initial }: { initial: string }): ReactElement => {
  const [value, setValue] = useState(initial);
  return (
    <Task.NewChannelNameField
      path={path.config.channel}
      namePath={path.config.name}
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

/** Renders the field with a function that answers for a typed name as the Core does. */
const renderAnswered = async () => {
  const key = planChannelNames(client, []);
  const input = await renderField("", { key });
  const answer = (name: string, planned: string): void => {
    planChannelNames(client, [[path.config.channel, planned]], {
      key,
      config: { name },
    });
  };
  return { input, answer };
};

const type = (input: HTMLElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
};

describe("NewChannelNameField", () => {
  it("should say what a deploy saves the typed name as", async () => {
    const { input, answer } = await renderAnswered();
    answer("tank", "tank_2");
    type(input, "tank");
    expect(await screen.findByText("Saves as tank_2")).toBeTruthy();
    type(input, "oil");
    await waitFor(() => expect(screen.queryByText(/^Saves as/)).toBeNull());
    act(() => answer("oil", "oil"));
    expect(screen.queryByText(/^Saves as/)).toBeNull();
  });

  it.each([
    ["text that is no handle", "Pressure (bar)", "pressure_bar"],
    ["capitals", "Tank", "tank"],
    ["a reserved word", "class", "_class"],
  ])("should say the handle that the Core makes of %s", async (_, typed, planned) => {
    const { input, answer } = await renderAnswered();
    answer(typed, planned);
    type(input, typed);
    expect(await screen.findByText(`Saves as ${planned}`)).toBeTruthy();
  });

  it("should say nothing of an answer for another text", async () => {
    const { input, answer } = await renderAnswered();
    answer("Fuel tank", "fuel_tank");
    type(input, "Fuel tank");
    expect(await screen.findByText("Saves as fuel_tank")).toBeTruthy();
    type(input, "Fuel tank.");
    await waitFor(() => expect(screen.queryByText(/^Saves as/)).toBeNull());
    expect(screen.queryByText(/^Creates folder/)).toBeNull();
    type(input, "Fuel tank.level");
    expect(screen.queryByText(/^(Saves as|Creates folder)/)).toBeNull();
  });

  it("should name the new folder by the handle that the Core makes of its text", async () => {
    const { input, answer } = await renderAnswered();
    type(input, "fuel.level");
    expect(await screen.findByText("Creates folder fuel")).toBeTruthy();
    type(input, "Fuel tank.level");
    await waitFor(() => expect(screen.queryByText(/^Creates folder/)).toBeNull());
    act(() => answer("Fuel tank.level", "fuel_tank.level"));
    expect(await screen.findByText("Creates folder fuel_tank")).toBeTruthy();
  });

  it("should leave the name of a path that ends at a folder to the input", async () => {
    const folder = await client.groups.create({
      name: uniqueName("engine"),
      scope: "channel",
    });
    const { input, answer } = await renderAnswered();
    answer(`${folder.handle}.`, `${folder.handle}.daq_ain0`);
    type(input, `${folder.handle}.`);
    expect(await screen.findByText("daq_ain0")).toBeTruthy();
    expect(screen.queryByText(/^Saves as/)).toBeNull();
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
    const { input, answer } = await renderAnswered();
    type(input, "oil.level");
    expect(await screen.findByText("Creates folder oil")).toBeTruthy();
    answer(`Fuel ${suffix}.level`, `${folder.handle}.level`);
    type(input, `Fuel ${suffix}.level`);
    expect(await screen.findByText(`Saves as ${folder.handle}.level`)).toBeTruthy();
    expect(screen.queryByText(/^Creates folder/)).toBeNull();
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
