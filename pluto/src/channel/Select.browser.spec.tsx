// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, group, type Synnax } from "@synnaxlabs/client";
import {
  builtInsFetches,
  createTestClient,
  holdRequests,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { id } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Channel } from "@/channel";
import { createSynnaxWrapper } from "@/testutil";

const TRIGGER_CLASS = "pluto-channel__trigger";
const FOLDER_CLASS = "pluto-channel__folder";

describe("Channel select", () => {
  const Wrapper = createSynnaxWrapper({ client: null });

  it("should mark the single select's trigger so forms can widen it", async () => {
    const c = await render(<Channel.SelectSingle value={0} onChange={vi.fn()} />, {
      wrapper: Wrapper,
    });
    expect(c.container.querySelector(`.${TRIGGER_CLASS}`)).not.toBeNull();
  });

  it("should show the select's own icon when no channel is selected", async () => {
    const c = await render(
      <Channel.SelectSingle value={0} onChange={vi.fn()} icon={<Icon.Time />} />,
      { wrapper: Wrapper },
    );
    const trigger = c.container.querySelector(`.${TRIGGER_CLASS}`);
    expect(trigger?.querySelector(".lyra-icon--time")).not.toBeNull();
  });

  it("should mark the multiple select's trigger so forms can widen it", async () => {
    const c = await render(<Channel.SelectMultiple value={[]} onChange={vi.fn()} />, {
      wrapper: Wrapper,
    });
    expect(c.container.querySelector(`.${TRIGGER_CLASS}`)).not.toBeNull();
  });

  it("should keep the single select's trigger mark beside the caller's trigger props", async () => {
    const c = await render(
      <Channel.SelectSingle
        value={0}
        onChange={vi.fn()}
        triggerProps={{ variant: "shadow", className: "custom" }}
      />,
      { wrapper: Wrapper },
    );
    const trigger = c.container.querySelector(`.${TRIGGER_CLASS}`);
    expect(trigger?.classList.contains("custom")).toBe(true);
    expect(trigger?.classList.contains("lyra-btn--shadow")).toBe(true);
  });

  it("should keep the multiple select's trigger mark beside the caller's trigger props", async () => {
    const c = await render(
      <Channel.SelectMultiple
        value={[]}
        onChange={vi.fn()}
        triggerProps={{ className: "custom" }}
      />,
      { wrapper: Wrapper },
    );
    const trigger = c.container.querySelector(`.${TRIGGER_CLASS}`);
    expect(trigger?.classList.contains("custom")).toBe(true);
  });

  describe("paths", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    const createFolder = async (parent?: group.Group): Promise<group.Group> =>
      await client.groups.create(
        parent == null
          ? { name: id.create(), scope: "channel" }
          : { name: id.create(), parent: group.resourceID(parent.key) },
      );

    const createChannel = async (folder?: group.Group): Promise<channel.Channel> =>
      await client.channels.create({
        name: `path_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder?.key,
      });

    const expectFolder = async (text: string): Promise<void> => {
      const folder = page.getByText(text, { exact: true });
      await expect.element(folder).toBeVisible();
      await expect.element(folder).toHaveClass(FOLDER_CLASS);
    };

    it("should show the folders of each listed channel's path", async () => {
      const outer = await createFolder();
      const inner = await createFolder(outer);
      const other = await createFolder();
      const [nested, sibling, top] = await Promise.all([
        createChannel(inner),
        createChannel(other),
        createChannel(),
      ]);
      const query = { where: { key: { in: [nested.key, sibling.key, top.key] } } };
      const c = await render(
        <Channel.SelectSingle value={0} onChange={vi.fn()} query={query} />,
        { wrapper: Wrapper },
      );
      await c.getByRole("button").click();
      await expect.element(page.getByText(top.name, { exact: true })).toBeVisible();
      await expectFolder(`${outer.name}.${inner.name}`);
      await expectFolder(other.name);
      expect(document.querySelectorAll(`.${FOLDER_CLASS}`)).toHaveLength(2);
    });

    it("should show the folders of the selected channel in the trigger", async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: Wrapper },
      );
      const triggerText = () =>
        c.container.querySelector(`.${TRIGGER_CLASS}`)?.textContent ?? "";
      await expect.poll(triggerText).toContain(ch.name);
      await expect.poll(triggerText).toContain(folder.name);
    });

    it("should show a cached channel in the trigger at once and its folders when its path arrives", async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const local = createTestClient();
      await local.channels.retrieve(ch.key);
      const { release } = holdRequests(local, "/channel/retrieve");
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: createSynnaxWrapper({ client: local }) },
      );
      const triggerText = () =>
        c.container.querySelector(`.${TRIGGER_CLASS}`)?.textContent ?? "";
      await expect.poll(triggerText).toContain(ch.name);
      expect(triggerText()).not.toContain(folder.name);
      release();
      await expect.poll(triggerText).toContain(folder.name);
    });

    it("should show the folders of a selected channel that the list leaves out", async () => {
      const folder = await createFolder();
      const [ch, other] = await Promise.all([createChannel(folder), createChannel()]);
      const c = await render(
        <Channel.SelectSingle
          value={ch.key}
          onChange={vi.fn()}
          query={{ where: { key: { in: [other.key] } } }}
        />,
        { wrapper: Wrapper },
      );
      const trigger = c.container.querySelector<HTMLElement>(`.${TRIGGER_CLASS}`);
      if (trigger == null) throw new Error("the select has no trigger");
      await userEvent.click(trigger);
      await expect.element(page.getByText(other.name, { exact: true })).toBeVisible();
      const row = page.getByRole("option", { name: new RegExp(ch.name) });
      await expect.element(row.getByText(folder.name, { exact: true })).toBeVisible();
    });

    it("should fade the folders before the name in a narrow trigger", async () => {
      let folder = await client.groups.create({
        name: `Instrumentation and sensors ${id.create()}`,
        scope: "channel",
      });
      for (let i = 0; i < 3; i++)
        folder = await client.groups.create({
          name: `Pressure transducers bank ${i} ${id.create()}`,
          parent: group.resourceID(folder.key),
        });
      const ch = await createChannel(folder);
      const c = await render(
        <div style={{ width: "220px" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => c.container.querySelector<HTMLElement>(`.${TRIGGER_CLASS}`);
      await expect
        .poll(() => trigger()?.querySelector(`.${FOLDER_CLASS}`))
        .not.toBeNull();
      const label = trigger()?.querySelector<HTMLElement>(".lyra-select__label");
      expect(label?.textContent).toEqual(ch.name);
      expect(label?.clientWidth).toBeGreaterThan(60);
      const el = trigger();
      expect(el?.scrollWidth).toBeLessThanOrEqual(el?.clientWidth ?? 0);
    });

    it("should show the folders right after the name in a wide trigger", async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const c = await render(
        <div style={{ width: "600px" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => c.container.querySelector<HTMLElement>(`.${TRIGGER_CLASS}`);
      await expect
        .poll(() => trigger()?.querySelector(`.${FOLDER_CLASS}`))
        .not.toBeNull();
      const label = trigger()?.querySelector<HTMLElement>(".lyra-select__label");
      const el = trigger()?.querySelector<HTMLElement>(`.${FOLDER_CLASS}`);
      if (label == null || el == null) throw new Error("trigger has no name or folder");
      const name = document.createRange();
      name.selectNodeContents(label);
      const room =
        label.getBoundingClientRect().right -
        name.getBoundingClientRect().right -
        parseFloat(getComputedStyle(label).paddingRight);
      expect(room).toBeLessThan(1);
      expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
    });

    it("should not widen a trigger that sizes to its content for the folders", async () => {
      const folder = await client.groups.create({
        name: `Instrumentation and sensors ${id.create()}`,
        scope: "channel",
      });
      const ch = await createChannel(folder);
      const c = await render(
        <div style={{ display: "inline-flex" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => c.container.querySelector<HTMLElement>(`.${TRIGGER_CLASS}`);
      await expect.poll(() => trigger()?.textContent ?? "").toContain(ch.name);
      const end = trigger()?.querySelector<HTMLElement>(
        ".lyra-select-single-trigger__end",
      );
      expect(end?.clientWidth).toEqual(0);
    });

    it("should show the folders of each channel in a multiple select", async () => {
      const folder = await createFolder();
      const ch = await createChannel(folder);
      const c = await render(
        <Channel.SelectMultiple
          value={[]}
          onChange={vi.fn()}
          query={{ where: { key: { in: [ch.key] } } }}
        />,
        { wrapper: Wrapper },
      );
      await c.getByRole("button").click();
      await expectFolder(folder.name);
    });
  });

  describe("query changes", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    it("should keep an open dialog and its search term and show the new results", async () => {
      const term = id.create();
      const [first, second, third] = await client.channels.create(
        ["first", "second", "third"].map((suffix) => ({
          name: `${term}_${suffix}`,
          dataType: DataType.FLOAT32,
          virtual: true,
        })),
      );
      const excluding = (key: channel.Key): Channel.ListQuery => ({
        where: { not: { key: { in: [key] } } },
      });
      const props = { value: 0, onChange: vi.fn(), virtual: false };
      const c = await render(
        <Channel.SelectSingle {...props} query={excluding(first.key)} />,
        { wrapper: Wrapper },
      );
      await c.getByRole("button").click();
      const search = page.getByPlaceholder(/search/i);
      await userEvent.fill(search, term);
      const searchElement = search.element();
      const text = (name: string) => page.getByText(name, { exact: true });
      await expect.element(text(second.name)).toBeInTheDocument();
      await expect.element(text(first.name)).not.toBeInTheDocument();

      await c.rerender(
        <Channel.SelectSingle {...props} query={excluding(second.key)} />,
      );

      await expect.element(text(first.name)).toBeInTheDocument();
      await expect.element(text(second.name)).not.toBeInTheDocument();
      await expect.element(text(third.name)).toBeInTheDocument();
      expect(search.element()).toBe(searchElement);
      await expect.element(search).toHaveValue(term);
    });
  });

  describe("drops", () => {
    const DROP_REGION_CLASS = "lyra-haul-drop-region";
    const TARGET = "Target";
    // Like a line plot axis, the select hides the channels that a plot cannot draw.
    const NUMERIC: Channel.ListQuery = {
      where: { not: { dataType: { in: [DataType.STRING, DataType.JSON] } } },
    };
    const isNumeric = (ch: channel.Channel): boolean => !ch.dataType.isVariable;
    // Like the Sift selects, the select hides calculated channels.
    const isStored = (ch: channel.Channel): boolean => !ch.isCalculated;

    // The client checks a list query from its cache once it holds the keys of the
    // built-in channels, which it reads after it connects.
    const createReadyClient = async (): Promise<Synnax> => {
      const client = createTestClient();
      const send = spyOnSend(client);
      await expect.poll(() => builtInsFetches(send).length).toBeGreaterThan(0);
      await builtInsFetches(send)[0];
      return client;
    };

    /**
     * Renders the select under test beside a select that hides no channel, and creates
     * a numeric channel and a text channel to drag.
     */
    const setUp = async (target: ReactElement) => {
      const client = await createReadyClient();
      const [numeric, text] = await client.channels.create([
        { name: `drop_${id.create()}`, dataType: DataType.FLOAT32, virtual: true },
        { name: `drop_${id.create()}`, dataType: DataType.STRING, virtual: true },
      ]);
      let dragged: channel.Key[] = [];
      const Source = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "source", key: "source" });
        return (
          <button
            aria-label="Source"
            onDragStart={(event) =>
              startDrag({
                event,
                items: dragged.map(Channel.createHaulItem),
                preview: null,
              })
            }
          />
        );
      };
      const Wrapper = createSynnaxWrapper({ client });
      await render(
        <Haul.Provider>
          <Wrapper>
            {target}
            <Channel.SelectMultiple
              value={[]}
              onChange={vi.fn()}
              triggerProps={{ "aria-label": "Every channel" }}
            />
            <Source />
          </Wrapper>
        </Haul.Provider>,
      );
      const every = page.getByRole("button", { name: "Every channel" });
      const source = page.getByRole("button", { name: "Source" });
      // The select that hides no channel marks itself in the same render as the target.
      const drag = async (keys: channel.Key[]): Promise<void> => {
        dragged = keys;
        fireEvent.dragStart(source.element(), { dataTransfer: new DataTransfer() });
        await expect.element(every).toHaveClass(DROP_REGION_CLASS);
      };
      const element = page.getByRole("button", { name: TARGET }).element();
      const drop = () => fireEvent.drop(element, { dataTransfer: new DataTransfer() });
      return { client, numeric, text, drag, drop, element };
    };

    it("should refuse a channel that a multiple select's query hides", async () => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          query={NUMERIC}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([text.key]);
      expect(element).not.toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should take only the channels that a multiple select's query lists", async () => {
      const onChange = vi.fn();
      const { numeric, text, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          query={NUMERIC}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([numeric.key, text.key]);
      expect(element).toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).toHaveBeenCalledExactlyOnceWith(
        [numeric.key],
        expect.anything(),
      );
    });

    it("should refuse a channel that a single select's query hides", async () => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        <Channel.SelectSingle
          value={0}
          onChange={onChange}
          query={NUMERIC}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([text.key]);
      expect(element).not.toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should refuse a channel that a select's filter hides", async () => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          filter={isNumeric}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([text.key]);
      expect(element).not.toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should refuse a calculated channel that a select's filter hides", async () => {
      const onChange = vi.fn();
      const { client, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          filter={isStored}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      const creator = createTestClient();
      const source = await creator.channels.create({
        name: `drop_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const calculated = await creator.channels.create({
        name: `drop_${id.create()}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      // A fetch without statuses caches a calculated channel with no status.
      await client.channels.retrieve([calculated.key]);
      await drag([calculated.key]);
      expect(element).not.toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should take a channel when only the Core can match the select's query", async () => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          query={{ where: { name: { regex: "^no_channel$" } } }}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([text.key]);
      expect(element).toHaveClass(DROP_REGION_CLASS);
      drop();
      expect(onChange).toHaveBeenCalledExactlyOnceWith([text.key], expect.anything());
    });
  });
});
