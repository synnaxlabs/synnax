// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label, status } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux } from "@synnaxlabs/pluto";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { createTestLabel } from "@/platform/label/testutil";
import { Status } from "@/platform/status";
import { Session } from "@/session";
import {
  awaitTextEditing,
  commitTextEdit,
  countEditableText,
  createConsoleWrapper,
  pickOption,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const createStatus = async (
  message = "a status message",
  labels: label.Key[] = [],
): Promise<status.Status> =>
  await client.statuses.set({
    name: uniqueName("status"),
    message,
    variant: "warning",
    labels,
  });

const item = Component.renderProp(Status.List.Item);

interface FixtureProps {
  status: status.Status;
  onSelect?: (keys: status.Key[]) => void;
}

const Fixture = ({ status: stat, onSelect = vi.fn() }: FixtureProps): ReactElement => {
  const { data, getItem } = List.useStaticData<status.Key, status.Status>({
    data: [stat],
  });
  return (
    <Select.Frame<status.Key, status.Status>
      multiple
      data={data}
      getItem={getItem}
      value={[]}
      onChange={onSelect}
    >
      <List.Scroll>
        <List.Items>{item}</List.Items>
      </List.Scroll>
    </Select.Frame>
  );
};
Fixture.displayName = "Fixture";

/** Shows a status as the status explorer does: from a live list of the Core. */
const LiveFixture = ({ statusKey }: { statusKey: status.Key }): ReactElement => {
  const { data, getItem, subscribe } = Flux.useList((c) => c.statuses, {
    name: "statuses",
    query: { where: { key: { in: [statusKey] } } },
  });
  return (
    <Select.Frame<status.Key, status.Status | undefined>
      multiple
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      value={[]}
      onChange={vi.fn()}
    >
      <List.Scroll>
        <List.Items>{item}</List.Items>
      </List.Scroll>
    </Select.Frame>
  );
};
LiveFixture.displayName = "LiveFixture";

const favoriteCheckbox = (): HTMLInputElement =>
  screen.getByRole("checkbox", { name: "Favorite" });

describe("Status.List.Item", () => {
  it("should draw the time since the status with tabular digits", async () => {
    const stat = await client.statuses.set({
      name: uniqueName("status"),
      message: "a status message",
      variant: "warning",
      time: TimeStamp.now().sub(TimeSpan.days(2)),
    });
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture status={stat} />, { wrapper });
    expect(treatment(await screen.findByText(/^2d/))).toBe("numeric");
  });

  it("should render the status name and message", async () => {
    const stat = await createStatus("something happened");
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture status={stat} />, { wrapper });
    await waitFor(() => expect(screen.getByText(stat.name)).toBeTruthy());
    expect(screen.getByText("something happened")).toBeTruthy();
  });

  it("should reflect the favorite state from the slice", async () => {
    const stat = await createStatus();
    const { wrapper } = await createConsoleWrapper({
      client,
      preloadedState: {
        [Session.Status.SLICE_NAME]: { version: 1, favorites: [stat.key] },
      },
    });
    render(<Fixture status={stat} />, { wrapper });
    await waitFor(() => expect(favoriteCheckbox().checked).toBe(true));
  });

  it("should toggle the favorite in the slice when the favorite button is clicked", async () => {
    const stat = await createStatus();
    const { wrapper, store } = await createConsoleWrapper({ client });
    render(<Fixture status={stat} />, { wrapper });
    await waitFor(() => expect(screen.getByText(stat.name)).toBeTruthy());
    expect(
      store.getState()[Session.Status.SLICE_NAME].favorites.includes(stat.key),
    ).toBe(false);
    fireEvent.click(favoriteCheckbox());
    await waitFor(() =>
      expect(
        store.getState()[Session.Status.SLICE_NAME].favorites.includes(stat.key),
      ).toBe(true),
    );
  });

  it("should rename the status in place", async () => {
    const stat = await createStatus();
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture status={stat} />, { wrapper });
    await screen.findByText(stat.name);
    await waitFor(() => expect(countEditableText(List.itemNameID(stat.key))).toBe(1));
    Text.edit(List.itemNameID(stat.key));
    const editor = await awaitTextEditing(List.itemNameID(stat.key));
    const renamed = uniqueName("renamed");
    commitTextEdit(editor, renamed);
    await waitFor(async () =>
      expect((await client.statuses.retrieve(stat.key)).name).toBe(renamed),
    );
  });

  it("should render the name as plain text for a viewer", async () => {
    const stat = await createStatus();
    const { wrapper } = await createConsoleWrapper({
      client: await roles.get("Viewer"),
    });
    render(<Fixture status={stat} />, { wrapper });
    await screen.findByText(stat.name);
    await act(async () => {});
    expect(countEditableText(List.itemNameID(stat.key))).toBe(0);
  });

  describe("labels", () => {
    it("should add a label from the picker", async () => {
      const lbl = await createTestLabel(client);
      const stat = await createStatus();
      const { wrapper } = await createConsoleWrapper({ client });
      render(<Fixture status={stat} />, { wrapper });
      fireEvent.click(await screen.findByRole("button", { name: "Labels" }));
      await pickOption(lbl.name, "Search labels...");
      await waitFor(async () =>
        expect((await client.statuses.retrieve(stat.key)).labels).toEqual([lbl.key]),
      );
    });

    it("should keep each tag in place while labels are added", async () => {
      const added = await Promise.all([1, 2, 3].map(() => createTestLabel(client)));
      const stat = await createStatus();
      const { wrapper } = await createConsoleWrapper({ client });
      render(<LiveFixture statusKey={stat.key} />, { wrapper });
      const trigger = await screen.findByRole("button", { name: "Labels" });
      const tagNames = (): string[] =>
        Array.from(trigger.querySelectorAll(".lyra-tag"), (t) => t.textContent);
      const snapshots: string[][] = [];
      const removedTags: string[] = [];
      const record = (records: MutationRecord[]): void => {
        if (records.length === 0) return;
        snapshots.push(tagNames());
        for (const r of records)
          r.removedNodes.forEach((n) => {
            if (n instanceof HTMLElement && n.matches(".lyra-tag"))
              removedTags.push(n.textContent);
          });
      };
      const observer = new MutationObserver(record);
      observer.observe(trigger, { childList: true, subtree: true });
      const written: label.Key[][] = [];
      onTestFinished(
        client.statuses.onWrite(({ key, labels }) => {
          if (key === stat.key) written.push(labels);
        }),
      );
      fireEvent.click(trigger);
      for (const [i, lbl] of added.entries()) {
        const search = await screen.findByPlaceholderText("Search labels...");
        fireEvent.change(search, { target: { value: lbl.name } });
        fireEvent.click(await screen.findByRole("option", { name: lbl.name }));
        // The cache takes each write of the Core, even one older than a later add, so
        // the next add waits for this one.
        await waitFor(() => expect(written.at(-1)).toHaveLength(i + 1));
      }
      expect(written.at(-1)).toEqual(added.map(({ key }) => key));
      const names = added.map(({ name }) => name);
      await waitFor(() => expect(tagNames()).toEqual(names));
      record(observer.takeRecords());
      observer.disconnect();
      // Each snapshot holds the first labels added, in the order the user added them.
      for (const snapshot of snapshots)
        expect(snapshot).toEqual(names.slice(0, snapshot.length));
      expect(removedTags).toEqual([]);
    });

    it("should leave the status unselected after a ctrl-click on its labels", async () => {
      const stat = await createStatus();
      const onSelect = vi.fn();
      const { wrapper } = await createConsoleWrapper({ client });
      render(<Fixture status={stat} onSelect={onSelect} />, { wrapper });
      const labels = await screen.findByRole("button", { name: "Labels" });
      // A ctrl-click on the status selects it, so the labels must stop their click.
      fireEvent.click(screen.getByText(stat.name), { ctrlKey: true });
      await waitFor(() => expect(onSelect).toHaveBeenCalledTimes(1));
      fireEvent.click(labels, { ctrlKey: true });
      await act(async () => {});
      expect(onSelect).toHaveBeenCalledTimes(1);
    });

    it("should remove a label from its tag", async () => {
      const lbl = await createTestLabel(client);
      const stat = await createStatus("a status message", [lbl.key]);
      const { wrapper } = await createConsoleWrapper({ client });
      render(<Fixture status={stat} />, { wrapper });
      const labels = await screen.findByRole("button", { name: "Labels" });
      fireEvent.click(await within(labels).findByLabelText(`Remove ${lbl.name}`));
      await waitFor(async () =>
        expect((await client.statuses.retrieve(stat.key)).labels).toEqual([]),
      );
    });

    it("should show the labels with no picker for a viewer", async () => {
      const lbl = await createTestLabel(client);
      const stat = await createStatus("a status message", [lbl.key]);
      const { wrapper } = await createConsoleWrapper({
        client: await roles.get("Viewer"),
      });
      render(<Fixture status={stat} />, { wrapper });
      await screen.findByText(lbl.name);
      await act(async () => {});
      expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
    });
  });
});
