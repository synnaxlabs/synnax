// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  link,
  type project,
  type resource,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import * as z from "zod";

import { Sources } from "@/feature/core-link/sources";
import { createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

interface Fixture {
  project: project.Project;
  /** The name of a folder of the project with two channels. */
  folder: string;
  channels: channel.Channel[];
}

const createFixture = async (): Promise<Fixture> => {
  const project = await client.projects.create({ name: uniqueName("Engine tests") });
  const parent: resource.ID = { type: "project", key: project.key };
  const { key, name } = await client.groups.create({
    name: uniqueName("Noisy"),
    scope: "channel",
    parent,
  });
  const channels = await client.channels.create(
    ["a", "b"].map((n) => ({
      name: uniqueName(n),
      dataType: DataType.FLOAT64,
      group: key,
      project: project.key,
    })),
  );
  return { project, folder: name, channels };
};

const formZ = z.object({ sources: link.copy.sourceZ.array() });
const path = deep.path<z.infer<typeof formZ>>();

const Value = (): ReactElement => (
  <output>{JSON.stringify(Form.useFieldValue(path.sources))}</output>
);

const Harness = ({ sources }: { sources: link.copy.Source[] }): ReactElement => {
  const form = Form.use({ schema: formZ, values: { sources } });
  return (
    <div style={{ width: 600, height: 600, display: "flex" }}>
      <Form.Form<typeof formZ> {...form}>
        <Sources.Field path={path.sources} />
        <Value />
      </Form.Form>
    </div>
  );
};

const EVERYTHING: link.copy.Source = {
  every: 1,
  aggregation: "decimate",
  excluded: false,
};

const renderField = async (sources: link.copy.Source[]): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  await renderSuspended(<Harness sources={sources} />, { wrapper });
  await screen.findByRole("tree", { name: "What to copy" });
};

const search = (term: string): void => {
  fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
    target: { value: term },
  });
};

/** A select adds its value to its label, as in "Samples of Vibration 1 of 10". */
const findChoice = async (line: string): Promise<HTMLElement> =>
  await screen.findByRole("button", {
    name: (name) => name.startsWith(`Samples of ${line} `),
  });

const choose = async (name: string, option: string): Promise<void> => {
  fireEvent.click(await findChoice(name));
  fireEvent.click(await screen.findByRole("option", { name: option }));
};

const expectSources = async (sources: unknown[]): Promise<void> =>
  await waitFor(() =>
    expect(JSON.parse(screen.getByRole("status").textContent ?? "")).toEqual(sources),
  );

describe("Sources.Field", () => {
  it("should leave out a folder, and show it on the channels in it", async () => {
    const { folder, channels } = await createFixture();
    await renderField([EVERYTHING]);
    search(folder);
    await choose(folder, "Do not copy");
    const [group] = await client.groups.retrieve({ where: { name: { eq: folder } } });
    await expectSources([
      EVERYTHING,
      {
        item: { type: "group", group: group.key },
        every: 1,
        aggregation: "decimate",
        excluded: true,
      },
    ]);
    const choice = await findChoice(channels[0].name);
    await waitFor(() => expect(choice.textContent).toEqual("Do not copy"));
  });

  it("should find a pasted list, and name what is not in it", async () => {
    const { channels } = await createFixture();
    await renderField([EVERYTHING]);
    const names = channels.map(({ name }) => name);
    const clipboardData = new DataTransfer();
    clipboardData.setData("text", [...names, "no_such_channel"].join("\n"));
    fireEvent(
      await screen.findByPlaceholderText("Search channels..."),
      new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
    );
    await screen.findByText("Not found: no_such_channel");
    for (const name of names) await findChoice(name);
  });

  it("should let a line follow the one above again", async () => {
    const { folder, project } = await createFixture();
    await renderField([
      EVERYTHING,
      {
        item: { type: "project", project: project.key },
        every: 10,
        aggregation: "decimate",
        excluded: false,
      },
    ]);
    search(folder);
    const choice = await findChoice(project.name);
    expect(choice.textContent).toEqual("1 of 10");
    expect((await findChoice(folder)).textContent).toEqual("1 of 10");
    await choose(project.name, "Same as All channels");
    await expectSources([EVERYTHING]);
    await waitFor(() => expect(choice.textContent).toEqual("Every sample"));
  });

  it("should take an option after a number was typed", async () => {
    const { channels } = await createFixture();
    const [{ key, name }] = channels;
    await renderField([EVERYTHING]);
    search(name);
    fireEvent.click(await findChoice(name));
    await userEvent.fill(
      await screen.findByRole("textbox", { name: "Samples per group" }),
      "50",
    );
    await userEvent.click(await screen.findByRole("option", { name: "1 of 10" }));
    await expectSources([
      EVERYTHING,
      {
        item: { type: "channel", channel: key },
        every: 10,
        aggregation: "decimate",
        excluded: false,
      },
    ]);
  });

  it("should take a number of samples that is not offered", async () => {
    const { channels } = await createFixture();
    const [{ key, name }] = channels;
    await renderField([EVERYTHING]);
    search(name);
    fireEvent.click(await findChoice(name));
    const input = await screen.findByRole("textbox", { name: "Samples per group" });
    fireEvent.change(input, { target: { value: "25" } });
    fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
    fireEvent.blur(input);
    await expectSources([
      EVERYTHING,
      {
        item: { type: "channel", channel: key },
        every: 25,
        aggregation: "decimate",
        excluded: false,
      },
    ]);
    const choice = await findChoice(name);
    await waitFor(() => expect(choice.textContent).toEqual("1 of 25"));
  });

  it("should copy averages once a number is picked", async () => {
    const { channels } = await createFixture();
    const [{ key, name }] = channels;
    await renderField([EVERYTHING]);
    search(name);
    fireEvent.click(await findChoice(name));
    await userEvent.click(await screen.findByRole("button", { name: "Average" }));
    await expectSources([EVERYTHING]);
    await userEvent.click(await screen.findByRole("option", { name: "Average of 10" }));
    await expectSources([
      EVERYTHING,
      {
        item: { type: "channel", channel: key },
        every: 10,
        aggregation: "average",
        excluded: false,
      },
    ]);
    const choice = await findChoice(name);
    await waitFor(() => expect(choice.textContent).toEqual("Average of 10"));
  });

  it("should take an even number of samples for the extremes", async () => {
    const { channels } = await createFixture();
    const item: link.copy.Item = { type: "channel", channel: channels[0].key };
    const { name } = channels[0];
    await renderField([
      EVERYTHING,
      { item, every: 25, aggregation: "decimate", excluded: false },
    ]);
    search(name);
    fireEvent.click(await findChoice(name));
    await userEvent.click(await screen.findByRole("button", { name: "Min/max" }));
    await expectSources([
      EVERYTHING,
      { item, every: 26, aggregation: "min_max", excluded: false },
    ]);
  });

  it("should give a line that follows another its own choice of averages", async () => {
    const { channels } = await createFixture();
    const [{ key, name }] = channels;
    const all: link.copy.Source = { ...EVERYTHING, every: 10 };
    await renderField([all]);
    search(name);
    fireEvent.click(await findChoice(name));
    await userEvent.click(await screen.findByRole("button", { name: "Average" }));
    await expectSources([
      all,
      {
        item: { type: "channel", channel: key },
        every: 10,
        aggregation: "average",
        excluded: false,
      },
    ]);
  });

  it("should drop averages that wait for a number once the choices close", async () => {
    const { channels } = await createFixture();
    const [{ name }] = channels;
    await renderField([EVERYTHING]);
    search(name);
    fireEvent.click(await findChoice(name));
    await userEvent.click(await screen.findByRole("button", { name: "Average" }));
    await screen.findByRole("option", { name: "Average of 10" });
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("option")).toBeNull());
    fireEvent.click(await findChoice(name));
    await screen.findByRole("option", { name: "1 of 10" });
    await expectSources([EVERYTHING]);
  });

  it("should offer to remove the choice of something that is gone", async () => {
    const { channels } = await createFixture();
    const gone: link.copy.Source = {
      item: { type: "channel", channel: channels[0].key },
      every: 10,
      aggregation: "decimate",
      excluded: false,
    };
    await client.channels.delete(channels[0].key);
    await renderField([EVERYTHING, gone]);
    const text = await screen.findByText(
      "1 choice is for something that is not in this list",
    );
    fireEvent.click(
      within(text.parentElement!).getByRole("button", { name: "Remove" }),
    );
    await expectSources([EVERYTHING]);
  });
});
