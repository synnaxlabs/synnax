// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Description } from "@synnaxlabs/lyra/description";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Tree } from "@/platform/tree";
import { UsedBy } from "@/platform/used-by";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const createChannels = async (count: number): Promise<channel.Channel[]> => {
  const base = uniqueName("use");
  const channels = await client.channels.create(
    Array.from({ length: count }, (_, i) => ({
      name: `${base}_${i + 1}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );
  onTestFinished(
    async () => await client.channels.delete(channels.map(({ key }) => key)),
  );
  return channels;
};

const createUse = (
  ch: channel.Channel,
  direction?: UsedBy.Use["direction"],
): UsedBy.Use => ({
  id: channel.resourceID(ch.key),
  direction,
});

const renderSummary = async (uses: UsedBy.Use[]): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  await act(async () =>
    render(
      <Tree.Provider items={{}}>
        <Description.List>
          <UsedBy.Summary uses={uses} />
        </Description.List>
      </Tree.Provider>,
      { wrapper },
    ),
  );
};

const facts = (): [string | null, (string | null)[]][] =>
  screen
    .getAllByRole("term")
    .map((term) => [
      term.textContent,
      Array.from(term.nextElementSibling?.firstElementChild?.children ?? []).map(
        (name) => name.textContent,
      ),
    ]);

describe("UsedBy.Summary", () => {
  it("should name the uses of each direction in order", async () => {
    const [a, b, c] = await createChannels(3);
    await renderSummary([
      createUse(c, "read"),
      createUse(b, "read"),
      createUse(a, "write"),
    ]);
    await screen.findByText(a.name);
    expect(facts()).toEqual([
      ["Written by", [a.name]],
      ["Read by", [b.name, c.name]],
    ]);
  });

  it("should call uses with no direction uses", async () => {
    const [a] = await createChannels(1);
    await renderSummary([createUse(a)]);
    await screen.findByText(a.name);
    expect(facts()).toEqual([["Used by", [a.name]]]);
  });

  it.each([
    { count: 4, names: 4, rest: null },
    { count: 5, names: 4, rest: "and 1 more" },
    { count: 7, names: 4, rest: "and 3 more" },
  ])("should show $names of $count names", async ({ count, names, rest }) => {
    const channels = await createChannels(count);
    await renderSummary(channels.map((ch) => createUse(ch, "read")));
    await screen.findByText(channels[0].name);
    const shown = channels.slice(0, names).map(({ name }) => name);
    expect(facts()).toEqual([["Read by", rest == null ? shown : [...shown, rest]]]);
  });

  it("should leave out a resource that no longer exists", async () => {
    const [kept, deleted] = await createChannels(2);
    await client.channels.delete(deleted.key);
    await renderSummary([createUse(kept, "read"), createUse(deleted, "read")]);
    await waitFor(() => expect(facts()).toEqual([["Read by", [kept.name]]]));
  });

  it("should show nothing with no uses", async () => {
    await renderSummary([]);
    expect(screen.queryAllByRole("term")).toEqual([]);
  });
});
