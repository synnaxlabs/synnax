// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  DataType,
  group,
  type resource,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  failRequests,
} from "@synnaxlabs/client/testutil";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import { deep, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Channel } from "@/platform/channel";
import { cacheFolders } from "@/platform/channel/testutil";
import { createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

interface Folder {
  key: group.Key;
  name: string;
  channels: channel.Channel[];
}

const createFolder = async (
  name: string,
  count: number,
  parent?: resource.ID,
): Promise<Folder> => {
  const { key, name: folderName } = await client.groups.create({
    name: uniqueName(name),
    scope: "channel",
    parent,
  });
  if (count === 0) return { key, name: folderName, channels: [] };
  const channels = await client.channels.create(
    Array.from({ length: count }, (_, i) => ({
      name: uniqueName(`${name}_${i}`),
      dataType: DataType.FLOAT64,
      group: key,
    })),
  );
  return { key, name: folderName, channels };
};

interface Stand {
  pressure: Folder;
  valve: Folder;
  all: channel.Channel[];
}

const createStand = async (): Promise<Stand> => {
  const [pressure, valve] = await Promise.all([
    createFolder("pressure", 2),
    createFolder("valve", 3),
  ]);
  return { pressure, valve, all: [...pressure.channels, ...valve.channels] };
};

interface HarnessProps {
  of?: channel.Channel[];
  /** What to choose from in place of a set list of channels. */
  query?: PChannel.ListQuery;
  initial?: channel.Channel[];
  sized?: boolean;
  preview?: boolean;
  partial?: ReadonlySet<string>;
  onPick?: (change: Channel.Change) => void;
}

const keysOf = (channels: channel.Channel[]): channel.Key[] =>
  channels.map(({ key }) => key);

/** Shows the chooser with the keys of its choice, in order, below it. */
const Harness = ({
  of = [],
  query: given,
  initial = [],
  sized = false,
  preview,
  partial,
  onPick,
}: HarnessProps): ReactElement => {
  const [query] = useState<PChannel.ListQuery>(
    () => given ?? { where: { key: { in: keysOf(of) } } },
  );
  const [value, setValue] = useState(() => keysOf(initial));
  const choices = Channel.useChoices(query);
  const sizes = Channel.useSizes();
  return (
    <div style={{ width: 500, height: 600 }}>
      <Channel.Chooser
        choices={choices}
        value={value}
        onChange={(next, change) => {
          setValue(next);
          onPick?.(change);
        }}
        partial={partial}
        sizes={sized ? sizes : undefined}
        preview={preview}
      />
      <output>{value.toSorted((a, b) => a - b).join(" ")}</output>
    </div>
  );
};

const renderChooser = async (props: HarnessProps, viewer = client): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: viewer });
  await renderSuspended(<Harness {...props} />, { wrapper });
  await screen.findByRole("tree", { name: "Channels" });
};

const fieldZ = z.object({
  channels: channel.keyZ.array().min(1, "Select at least one channel"),
});
const path = deep.path<z.infer<typeof fieldZ>>();

interface FieldHarnessProps {
  of: channel.Channel[];
  initial?: channel.Channel[];
}

/** Shows the chooser as a form field in a box with a set height. */
const FieldHarness = ({ of, initial = of }: FieldHarnessProps): ReactElement => {
  const [query] = useState<PChannel.ListQuery>(() => ({
    where: { key: { in: keysOf(of) } },
  }));
  const form = Form.use({ schema: fieldZ, values: { channels: keysOf(initial) } });
  return (
    <Flex.Box y role="group" style={{ width: 500, height: 600 }}>
      <Form.Form<typeof fieldZ> {...form}>
        <Channel.ChooserField path={path.channels} query={query} />
      </Form.Form>
    </Flex.Box>
  );
};

const expectChosen = async (channels: channel.Channel[]): Promise<void> =>
  await waitFor(() =>
    expect(screen.getByRole("status").textContent).toEqual(
      keysOf(channels)
        .toSorted((a, b) => a - b)
        .join(" "),
    ),
  );

const findCheck = async (name: string | RegExp): Promise<HTMLInputElement> =>
  await screen.findByRole("checkbox", { name });

const check = async (name: string | RegExp, init?: MouseEventInit): Promise<void> => {
  fireEvent.click(await findCheck(name), init);
};

const search = (term: string): HTMLElement => {
  const input = screen.getByPlaceholderText("Search channels...");
  fireEvent.change(input, { target: { value: term } });
  return input;
};

/** The names of the lines, from the top. */
const namesOfLines = (): string[] =>
  screen
    .getAllByRole("checkbox")
    .map((el) => el.getAttribute("aria-label") ?? "")
    .map((label) => label.replace("Select ", ""));

describe("Channel.Chooser", () => {
  it("should take and leave every channel of a folder with one check", async () => {
    const { all, valve } = await createStand();
    await renderChooser({ of: all });
    await check(`Select ${valve.name}`);
    await expectChosen(valve.channels);
    await check(`Select ${valve.name}`);
    await expectChosen([]);
  });

  it("should show a folder with some channels chosen as partly checked, and then take the rest", async () => {
    const { all, pressure, valve } = await createStand();
    const [first] = valve.channels;
    await renderChooser({ of: all, initial: [first] });
    const folder = await findCheck(`Select ${valve.name}`);
    expect(folder.indeterminate).toBe(true);
    expect(screen.getByText("1 of 3")).toBeTruthy();
    // The folder of a chosen channel starts open, and the others start closed.
    expect(await findCheck(`Select ${first.name}`)).toBeTruthy();
    expect(screen.queryByText(pressure.channels[0].name)).toBeNull();
    fireEvent.click(folder);
    await expectChosen(valve.channels);
  });

  describe("onChange", () => {
    it("should tell a folder from its channels, ticked one by one", async () => {
      const { all, valve } = await createStand();
      const onPick = vi.fn();
      await renderChooser({ of: all, initial: [valve.channels[0]], onPick });
      await check(`Select ${valve.name}`);
      const folder = [`folder/${valve.key}`];
      expect(onPick).toHaveBeenLastCalledWith({ lines: folder, on: true });
      const [{ key, name }] = valve.channels;
      await check(`Select ${name}`);
      expect(onPick).toHaveBeenLastCalledWith({ lines: [`channel/${key}`], on: false });
    });

    it("should name the channels of a search, also on a check of their folder", async () => {
      const { all, valve } = await createStand();
      const onPick = vi.fn();
      await renderChooser({ of: all, onPick });
      search("valve_");
      await check("Select 3 matches");
      const lines = valve.channels.map(({ key }) => `channel/${key}`);
      expect(onPick).toHaveBeenCalledOnce();
      const [change] = onPick.mock.lastCall!;
      expect(change.on).toBe(true);
      expect(change.lines.toSorted()).toEqual(lines.toSorted());
      await check(`Select ${valve.name}`);
      expect(onPick.mock.lastCall![0].lines.toSorted()).toEqual(lines.toSorted());
    });
  });

  it("should name a channel of a search by the key of its line", async () => {
    const { channels } = await createFolder("pump", 2);
    const leaves = channels.map((ch, i) => ({
      key: `line ${i}`,
      name: ch.name,
      path: ch.name,
      channel: ch,
    }));
    const root = { key: Channel.ROOT, name: "All channels", path: "", branches: [] };
    const onChange = vi.fn();
    const { wrapper } = await createConsoleWrapper({ client });
    await renderSuspended(
      <div style={{ width: 500, height: 600 }}>
        <Channel.Chooser
          choices={{ root: { ...root, leaves } }}
          value={[]}
          onChange={onChange}
        />
      </div>,
      { wrapper },
    );
    await screen.findByRole("tree", { name: "Channels" });
    const [, { key, name }] = channels;
    search(name);
    await check(`Select ${name}`);
    const change = { lines: ["line 1"], on: true };
    expect(onChange).toHaveBeenCalledExactlyOnceWith([key], change);
  });

  it("should show a full folder as partly checked when the caller says so", async () => {
    const { all, valve } = await createStand();
    const onPick = vi.fn();
    await renderChooser({
      of: all,
      initial: valve.channels,
      partial: new Set([`folder/${valve.key}`]),
      onPick,
    });
    const folder = await findCheck(`Select ${valve.name}`);
    expect(folder.indeterminate).toBe(true);
    expect(screen.getByText("3 of 3")).toBeTruthy();
    fireEvent.click(folder);
    const change = { lines: [`folder/${valve.key}`], on: true };
    expect(onPick).toHaveBeenCalledExactlyOnceWith(change);
  });

  it("should leave out a folder with no channel to choose", async () => {
    const [{ all, pressure, valve }] = await Promise.all([
      createStand(),
      createFolder("empty", 0),
    ]);
    await renderChooser({ of: all });
    await findCheck(`Select ${valve.name}`);
    expect(namesOfLines()).toEqual(["All channels", pressure.name, valve.name]);
  });

  it("should draw a folder that holds only a folder as one line with it", async () => {
    const outer = await createFolder("outer", 0);
    const inner = await createFolder("inner", 2, group.resourceID(outer.key));
    await renderChooser({ of: inner.channels });
    await check(`Select ${outer.name}.${inner.name}`);
    await expectChosen(inner.channels);
  });

  it("should let * stand for any text in a search", async () => {
    const { all, valve } = await createStand();
    await renderChooser({ of: all });
    search(`${valve.name}*_1`);
    await check("Select 1 match");
    await expectChosen([valve.channels[1]]);
  });

  it("should add every match of a search to the choice on Enter", async () => {
    const { all, pressure, valve } = await createStand();
    await renderChooser({ of: all, initial: [pressure.channels[0]] });
    const input = search("valve");
    await findCheck("Select 3 matches");
    fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
    await expectChosen([pressure.channels[0], ...valve.channels]);
    // A second press has nothing to add, and takes nothing out.
    fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
    await expectChosen([pressure.channels[0], ...valve.channels]);
  });

  it("should find the names of a copied list, and name the ones that no channel has", async () => {
    const { all, pressure, valve } = await createStand();
    await renderChooser({ of: all });
    const copied = [pressure.channels[1], valve.channels[2]];
    const clipboardData = new DataTransfer();
    clipboardData.setData(
      "text/plain",
      [copied[0].name, "no_such_channel", copied[1].name].join("\n"),
    );
    fireEvent(
      screen.getByPlaceholderText("Search channels..."),
      new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
    );
    await check("Select 2 matches");
    await expectChosen(copied);
    expect(screen.getByText("Not found: no_such_channel")).toBeTruthy();
  });

  it("should take every channel between two checks with Shift", async () => {
    const { all, valve } = await createStand();
    await renderChooser({ of: all });
    search("valve_");
    await findCheck("Select 3 matches");
    const names = valve.channels.map(({ name }) => name);
    const lines = namesOfLines().filter((name) => names.includes(name));
    expect(lines).toHaveLength(3);
    await check(`Select ${lines[0]}`);
    await check(`Select ${lines[2]}`, { shiftKey: true });
    await expectChosen(valve.channels);
  });

  it("should list only the choice, and keep a line in place when its check goes", async () => {
    const { all, pressure, valve } = await createStand();
    const [first, second] = pressure.channels;
    await renderChooser({ of: all, initial: [first, valve.channels[1]] });
    fireEvent.click(screen.getByText("Show selected"));
    await findCheck("Select Selected");
    expect(namesOfLines().some((name) => name.includes(second.name))).toBe(false);
    const line = new RegExp(first.name);
    await check(line);
    await expectChosen([valve.channels[1]]);
    expect((await findCheck(line)).checked).toBe(false);
    fireEvent.click(screen.getByText("Show all"));
    expect(await findCheck("Select All channels")).toBeTruthy();
  });

  it("should count the chosen channels that are not in the list, and take them out", async () => {
    const { pressure, valve } = await createStand();
    await renderChooser({
      of: valve.channels,
      initial: [pressure.channels[0], valve.channels[0]],
    });
    expect(screen.getByText("1 selected channel is not in this list")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await expectChosen([valve.channels[0]]);
    expect(screen.queryByText(/not in this list/)).toBeNull();
  });

  it("should show only the chosen channels in a preview, and no way to change them", async () => {
    const { all, pressure, valve } = await createStand();
    const [first] = valve.channels;
    await renderChooser({ of: all, initial: [first], preview: true });
    const line = await screen.findByText(new RegExp(first.name));
    expect(screen.queryByText(new RegExp(pressure.name))).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(screen.queryByRole("button", { name: /1 selected/ })).toBeNull();
    fireEvent.click(line);
    fireEvent.keyDown(search(first.name), { key: "Enter", code: "Enter" });
    await expectChosen([first]);
  });

  it("should say so when a preview has no chosen channels", async () => {
    const { all } = await createStand();
    await renderChooser({ of: all, preview: true });
    expect(screen.getByText("No channels selected")).toBeTruthy();
  });

  it("should only count the chosen channels that a preview does not list", async () => {
    const { pressure, valve } = await createStand();
    await renderChooser({
      of: valve.channels,
      initial: [pressure.channels[0]],
      preview: true,
    });
    expect(screen.getByText("1 selected channel is not in this list")).toBeTruthy();
    expect(screen.queryByText("No channels selected")).toBeNull();
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  it("should fill the box of its form field", async () => {
    const { all } = await createStand();
    const { wrapper } = await createConsoleWrapper({ client });
    await renderSuspended(<FieldHarness of={all} />, { wrapper });
    const list = await screen.findByRole("tree", { name: "Channels" });
    const box = screen.getByRole("group").getBoundingClientRect();
    expect(list.getBoundingClientRect().height).toBeGreaterThan(box.height / 2);
  });

  it("should clear the search on Escape", async () => {
    const { all } = await createStand();
    await renderChooser({ of: all });
    const input = search("valve");
    await findCheck("Select 3 matches");
    fireEvent.keyDown(input, { key: "Escape", code: "Escape" });
    expect(await findCheck("Select All channels")).toBeTruthy();
  });

  describe("with a cached list that nobody watched for a while", () => {
    it("should list a channel that is newer than the cached list", async () => {
      const { key, name, channels } = await createFolder("valve", 2);
      const viewer = createTestClient();
      const query = { where: { groups: [key] } };
      await Promise.all([PChannel.retrieveList(viewer, query), cacheFolders(viewer)]);
      const late = await client.channels.create({
        name: uniqueName("late"),
        dataType: DataType.FLOAT64,
        group: key,
      });
      await renderChooser({ query }, viewer);
      // The first tree holds it, since a dialog takes its first choice from that tree.
      fireEvent.click(screen.getByRole("checkbox", { name: `Select ${name}` }));
      await expectChosen([...channels, late]);
    });

    it("should say why it cannot list the channels until the Core answers", async () => {
      const { key } = await createFolder("valve", 2);
      // The client also reports the failure of its own background reads.
      const viewer = createTestClient({ onInternalError: () => {} });
      const query = { where: { groups: [key] } };
      await PChannel.retrieveList(viewer, query);
      let failing = true;
      failRequests(
        viewer,
        (target) => failing && target === "/channel/retrieve",
        new Error("the disk is gone"),
      );
      const { wrapper } = await createConsoleWrapper({ client: viewer });
      await renderSuspended(<Harness query={query} />, { wrapper });
      expect(await screen.findByText("Failed to retrieve channels")).toBeTruthy();
      expect(screen.queryByRole("tree", { name: "Channels" })).toBeNull();
      failing = false;
      expect(await screen.findByRole("tree", { name: "Channels" })).toBeTruthy();
      expect(screen.queryByText("Failed to retrieve channels")).toBeNull();
    });
  });

  it("should not say that a channel has no data when the user cannot read it", async () => {
    const { all, valve } = await createStand();
    const viewer = await createTestClientWithPolicy(client, [
      {
        name: uniqueName("channels"),
        objects: [
          user.TYPE_RESOURCE_ID,
          access.role.TYPE_RESOURCE_ID,
          access.policy.TYPE_RESOURCE_ID,
          channel.TYPE_RESOURCE_ID,
          group.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      },
    ]);
    await renderChooser({ of: all, sized: true }, viewer);
    await findCheck(`Select ${valve.name}`);
    const sort = screen.getByText("Name").closest("button");
    await waitFor(() => expect(sort?.getAttribute("aria-disabled")).toBeNull());
    expect(screen.queryByText("No data")).toBeNull();
  });

  it("should put the folder with the most saved data first on request", async () => {
    const { all, pressure, valve } = await createStand();
    await client.write(TimeStamp.seconds(1), {
      time: [TimeStamp.seconds(1), TimeStamp.seconds(2)],
      [valve.channels[0].key]: [1, 2],
    });
    await renderChooser({ of: all, sized: true });
    expect(await screen.findByText("No data")).toBeTruthy();
    expect(namesOfLines()).toEqual(["All channels", pressure.name, valve.name]);
    fireEvent.click(screen.getByText("Name"));
    await waitFor(() =>
      expect(namesOfLines()).toEqual(["All channels", valve.name, pressure.name]),
    );
  });

  it("should say why it has no sizes, and read them again on a click", async () => {
    const { all } = await createStand();
    let fails = true;
    failRequests(
      client,
      (target) => fails && target === "/frame/disk-usage",
      new Error("the records are gone"),
    );
    await renderChooser({ of: all, sized: true });
    const failed = await screen.findByRole("button", { name: /Name/ });
    await waitFor(() => expect(failed.getAttribute("aria-disabled")).toBeNull());
    fireEvent.pointerOver(failed, { pointerType: "mouse" });
    const tooltip = await screen.findByRole("tooltip");
    expect(
      within(tooltip).getByText(
        "Failed to read the sizes. Click to try again. The records are gone",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("No data")).toBeNull();
    fails = false;
    fireEvent.click(failed);
    expect(await screen.findAllByText("No data")).not.toHaveLength(0);
    fireEvent.click(screen.getByText("Name"));
    expect(await screen.findByText("Largest first")).toBeTruthy();
  });
});
