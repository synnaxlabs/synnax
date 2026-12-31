// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { setupBrowser } from "@synnaxlabs/lyra/styletest";
import { disableActEnvironment } from "@synnaxlabs/lyra/testutil";
import { deep } from "@synnaxlabs/x";
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Task } from "@/platform/task";
import { renderInTaskForm } from "@/platform/task/testutil";

setupBrowser();
disableActEnvironment();

interface Item extends Task.Channel {
  channel: channel.Key;
}

const path = deep.path<{ config: { channels: Item[] } }>().config.channels;

const ChannelItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => (
  <Task.Views.ListChannelItem
    {...rest}
    itemKey={itemKey}
    path={path[itemKey]}
    channel={0}
    selectable
  >
    {itemKey}
  </Task.Views.ListChannelItem>
);

const listItem = Component.renderProp(ChannelItem);

const renderList = () =>
  renderInTaskForm(
    <Task.Views.List<Item>
      path={path}
      createChannel={() => null}
      listItem={listItem}
      columns={[]}
    />,
    { values: { config: { channels: [{ key: "a", disabled: false, channel: 0 }] } } },
  );

const findButton = async () => await screen.findByRole("button", { name: "Channel" });

const findSearch = async () => await screen.findByPlaceholderText("Search channels...");

/** The box and the look of an element and of its icon. */
const lookOf = (button: HTMLElement) =>
  [button, button.querySelector("svg")!].map((el) => {
    const { color, background, border, borderRadius, boxShadow, opacity, cursor } =
      getComputedStyle(el);
    return {
      box: el.getBoundingClientRect().toJSON(),
      style: { color, background, border, borderRadius, boxShadow, opacity, cursor },
    };
  });

describe("ChannelSelectButton", () => {
  it("should open the select on the first click", async () => {
    await renderList();
    await userEvent.click(await findButton());
    await waitFor(async () => expect(document.activeElement).toBe(await findSearch()));
  });

  it.each(["{Enter}", " "])("should open the select on the key '%s'", async (key) => {
    await renderList();
    (await findButton()).focus();
    await userEvent.keyboard(key);
    await waitFor(async () => expect(document.activeElement).toBe(await findSearch()));
  });

  it("should take the focus back when the select closes", async () => {
    await renderList();
    await userEvent.click(await findButton());
    await findSearch();
    await userEvent.keyboard("{Escape}");
    await waitFor(async () => expect(document.activeElement).toBe(await findButton()));
  });

  it.each([undefined, "error", "warning"] as const)(
    "should look the same once the select is mounted, with the status %s",
    async (variant) => {
      const { form } = await renderList();
      if (variant != null)
        act(() =>
          form.current!.setStatus(path.a.channel, { key: "a", variant, message: "No" }),
        );
      const before = await findButton();
      const look = lookOf(before);
      const attributes = before.getAttributeNames();
      await userEvent.click(before);
      await findSearch();
      await userEvent.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const after = await findButton();
      expect(after).not.toBe(before);
      after.blur();
      // A hover of the body finds it by its text, which a tooltip that closes changes.
      await userEvent.unhover(document.body);
      await waitFor(() => expect(lookOf(after)).toEqual(look));
      expect(after.getAttributeNames().filter((n) => n.startsWith("aria"))).toEqual(
        attributes.filter((n) => n.startsWith("aria")),
      );
    },
  );
});
