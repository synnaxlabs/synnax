// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, group, type Synnax } from "@synnaxlabs/client";
import {
  builtinsFetches,
  createChannelGroup,
  createTestClient,
  holdRequests,
  newCalculatedChannel,
  newPortChannel,
  newVirtualChannel,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { clickInPage, fillInPage } from "@synnaxlabs/lyra/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Channel } from "@/channel";
import { createSynnaxWrapper } from "@/testutil";

const TRIGGER_CLASS = "pluto-channel__trigger";
const FOLDER_CLASS = "pluto-channel__aside";

const queryTrigger = (within: Element): HTMLElement | null =>
  within.querySelector<HTMLElement>(`.${TRIGGER_CLASS}`);

const triggerText = (within: Element): string =>
  queryTrigger(within)?.textContent ?? "";

describe("Channel select", () => {
  const Wrapper = createSynnaxWrapper({ client: null });

  it("should show the select's own icon when no channel is selected", async () => {
    const c = await render(
      <Channel.SelectSingle value={0} onChange={vi.fn()} icon={<Icon.Time />} />,
      { wrapper: Wrapper },
    );
    const trigger = queryTrigger(c.container);
    expect(trigger?.querySelector(".lyra-icon--time")).not.toBeNull();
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
    const trigger = queryTrigger(c.container);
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
    const trigger = queryTrigger(c.container);
    expect(trigger?.classList.contains("custom")).toBe(true);
  });

  describe("deleted channels", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    it("should say that the single select's channel is deleted", async () => {
      const ch = await newVirtualChannel(client);
      await client.channels.delete(ch.key);
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: Wrapper },
      );
      await expect
        .element(c.getByRole("button", { name: "Channel" }))
        .toHaveTextContent("Deleted channel");
    });

    it("should say that a channel is deleted once the Core deletes it", async () => {
      const ch = await newVirtualChannel(client);
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: Wrapper },
      );
      await expect.element(c.getByText(ch.name, { exact: true })).toBeVisible();
      await client.channels.delete(ch.key);
      await expect
        .element(c.getByRole("button", { name: "Channel" }))
        .toHaveTextContent("Deleted channel");
    });

    it("should name a deleted channel beside a live one in the multiple select", async () => {
      const [kept, gone] = await Promise.all([
        newVirtualChannel(client),
        newVirtualChannel(client),
      ]);
      await client.channels.delete(gone.key);
      const c = await render(
        <div style={{ width: 800 }}>
          <Channel.SelectMultiple value={[kept.key, gone.key]} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      await expect.element(c.getByText(kept.name, { exact: true })).toBeVisible();
      await expect.element(c.getByText("Deleted channel")).toBeVisible();
      await expect.element(c.getByText(gone.key.toString())).not.toBeInTheDocument();
    });
  });

  describe("a channel with no name", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    const create = async (): Promise<channel.Channel> => {
      const handle = `ch_${id.create()}`;
      const ch = await client.channels.create({
        handle,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      expect(ch.name).toBe("");
      return ch;
    };

    it("should show the handle in the single select", async () => {
      const { key, handle } = await create();
      const c = await render(
        <Channel.SelectSingle value={key} onChange={vi.fn()} allowNone />,
        { wrapper: Wrapper },
      );
      await expect.poll(() => triggerText(c.container)).toBe(handle);
      expect(
        c.container.querySelector(`[aria-label="Clear ${handle}"]`),
      ).not.toBeNull();
    });

    it("should show the handle in the multiple select", async () => {
      const { key, handle } = await create();
      const c = await render(
        <Channel.SelectMultiple value={[key]} onChange={vi.fn()} />,
        { wrapper: Wrapper },
      );
      await expect.element(c.getByText(handle, { exact: true })).toBeVisible();
    });
  });

  describe("menu", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    const renderMenu: Channel.RenderMenu = ({ keys }) => (
      <Menu.Menu>
        <Menu.Item itemKey="open">{`menu for ${keys.join(",")}`}</Menu.Item>
      </Menu.Menu>
    );

    const rightClick = async (target: Locator): Promise<void> => {
      await expect.element(target).toBeVisible();
      await userEvent.click(target, { button: "right" });
    };

    const expectMenu = async (key: channel.Key): Promise<void> =>
      await expect
        .element(page.getByRole("menuitem", { name: `menu for ${key}` }))
        .toBeVisible();

    interface OptionProps extends Pick<Channel.SelectSingleProps, "query"> {
      onChange: () => void;
    }

    it.each<[string, (props: OptionProps) => ReactElement]>([
      ["single", (props) => <Channel.SelectSingle value={0} {...props} />],
      ["multiple", (props) => <Channel.SelectMultiple value={[]} {...props} />],
    ])(
      "should open the menu of a channel on its option in a %s select, and close the list when an item acts",
      async (_, renderSelect) => {
        const ch = await newVirtualChannel(client);
        const query = { where: { key: { in: [ch.key] } } };
        const onChange = vi.fn();
        const c = await render(
          <Channel.MenuProvider value={renderMenu}>
            {renderSelect({ query, onChange })}
          </Channel.MenuProvider>,
          { wrapper: Wrapper },
        );
        await clickInPage(c.getByRole("button"));
        const option = page.getByRole("option", { name: ch.name });
        await rightClick(option);
        await expectMenu(ch.key);
        await userEvent.click(page.getByRole("menuitem"));
        await expect.element(option).not.toBeInTheDocument();
        expect(onChange).not.toHaveBeenCalled();
      },
    );

    it("should open the menu of the chosen channel on the trigger", async () => {
      const ch = await newVirtualChannel(client);
      const c = await render(
        <Channel.MenuProvider value={renderMenu}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </Channel.MenuProvider>,
        { wrapper: Wrapper },
      );
      await rightClick(c.getByText(ch.name, { exact: true }));
      await expectMenu(ch.key);
    });

    it("should open the menu of one of several chosen channels on its tag", async () => {
      const [a, b] = await Promise.all([
        newVirtualChannel(client),
        newVirtualChannel(client),
      ]);
      const c = await render(
        <Channel.MenuProvider value={renderMenu}>
          <div style={{ width: 800 }}>
            <Channel.SelectMultiple value={[a.key, b.key]} onChange={vi.fn()} />
          </div>
        </Channel.MenuProvider>,
        { wrapper: Wrapper },
      );
      await rightClick(c.getByText(b.name, { exact: true }));
      await expectMenu(b.key);
    });

    it("should open no menu on a deleted channel", async () => {
      const ch = await newVirtualChannel(client);
      await client.channels.delete(ch.key);
      const c = await render(
        <Channel.MenuProvider value={renderMenu}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </Channel.MenuProvider>,
        { wrapper: Wrapper },
      );
      await rightClick(c.getByText("Deleted channel"));
      await expect.element(page.getByRole("menuitem")).not.toBeInTheDocument();
    });

    it("should open no menu with no provider", async () => {
      const ch = await newVirtualChannel(client);
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: Wrapper },
      );
      await rightClick(c.getByText(ch.name, { exact: true }));
      await expect.element(page.getByRole("menuitem")).not.toBeInTheDocument();
    });
  });

  describe("paths", () => {
    const client = createTestClient();
    const Wrapper = createSynnaxWrapper({ client });

    const expectFolder = async (text: string): Promise<void> => {
      const folder = page.getByText(text, { exact: true });
      await expect.element(folder).toBeVisible();
      await expect.element(folder).toHaveClass(FOLDER_CLASS);
    };

    it("should show the folders of each listed channel's path", async () => {
      const outer = await createChannelGroup(client);
      const inner = await createChannelGroup(client, outer);
      const other = await createChannelGroup(client);
      const [nested, sibling, top] = await Promise.all([
        newVirtualChannel(client, inner),
        newVirtualChannel(client, other),
        newVirtualChannel(client),
      ]);
      const query = { where: { key: { in: [nested.key, sibling.key, top.key] } } };
      const c = await render(
        <Channel.SelectSingle value={0} onChange={vi.fn()} query={query} />,
        { wrapper: Wrapper },
      );
      await clickInPage(c.getByRole("button"));
      await expect.element(page.getByText(top.name, { exact: true })).toBeVisible();
      await expectFolder(`${outer.handle}.${inner.handle}`);
      await expectFolder(other.handle);
      expect(document.querySelectorAll(`.${FOLDER_CLASS}`)).toHaveLength(2);
    });

    it.each([Theming.SYNNAX_LIGHT, Theming.SYNNAX_DARK])(
      "should keep the folder legible on the highlighted channel in $key",
      async (theme) => {
        const folder = await createChannelGroup(client);
        const a = await newVirtualChannel(client, folder);
        const b = await newVirtualChannel(client, folder);
        const query = { where: { key: { in: [a.key, b.key] } } };
        const c = await render(
          <Theming.Provider theme={theme}>
            <Channel.SelectSingle value={0} onChange={vi.fn()} query={query} />
          </Theming.Provider>,
          { wrapper: Wrapper },
        );
        await clickInPage(c.getByRole("button"));
        const options = page.getByRole("option").filter({ hasText: folder.handle });
        const first = options.nth(0);
        const second = options.nth(1);
        await expect.element(second).toBeVisible();
        const pathColor = (option: Locator) =>
          computed(option.getByText(folder.handle).element(), "color");
        const expectHighlight = async (active: Locator, idle: Locator) => {
          const background = () => computed(active.element(), "background-color");
          await expect.poll(background).toBe(resolve("var(--pluto-fill-hover)"));
          const foreground = pathColor(active);
          expect(color.contrast(foreground, background())).toBeGreaterThanOrEqual(4.5);
          expect(foreground).toBe(resolve("var(--pluto-gray-l10)"));
          expect(pathColor(idle)).toBe(resolve("var(--pluto-gray-l9)"));
        };
        await userEvent.hover(second);
        await userEvent.hover(first);
        await expectHighlight(first, second);
        await userEvent.keyboard("{ArrowDown}");
        await expectHighlight(second, first);
      },
    );

    it("should emphasize the selected path at rest and on hover", async () => {
      const folder = await createChannelGroup(client);
      const ch = await newVirtualChannel(client, folder);
      const query = { where: { key: { in: [ch.key] } } };
      const c = await renderThemed(
        <Wrapper>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} query={query} />
        </Wrapper>,
      );
      await clickInPage(c.getByRole("button"));
      const active = resolve("var(--pluto-gray-l10)");
      const selected = page.getByRole("option", { selected: true });
      const path = selected.getByText(folder.handle);
      await expect.element(path).toHaveStyle({ color: active });
      await userEvent.hover(selected);
      await expect.element(path).toHaveStyle({ color: active });
    });

    it.each([false, true])(
      "should keep the trigger path muted inside an option with selected=%s",
      async (selected) => {
        const folder = await createChannelGroup(client);
        const ch = await newVirtualChannel(client, folder);
        const c = await renderThemed(
          <Wrapper>
            <List.Item role="option" itemKey="tag" selected={selected}>
              <div style={{ width: "600px" }}>
                <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
              </div>
            </List.Item>
          </Wrapper>,
        );
        const trigger = c.getByRole("button");
        const path = trigger.getByText(folder.handle);
        await expect.element(path).toBeVisible();
        const idle = resolve("var(--pluto-gray-l9)");
        expect(computed(path.element(), "color")).toBe(idle);
        await userEvent.hover(trigger);
        expect(computed(path.element(), "color")).toBe(idle);
      },
    );

    it("should show a cached channel in the trigger at once and its folders when its path arrives", async () => {
      const folder = await createChannelGroup(client);
      const ch = await newVirtualChannel(client, folder);
      const local = createTestClient();
      await local.channels.retrieve(ch.key);
      const { release } = holdRequests(local, "/channel/retrieve");
      const c = await render(
        <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />,
        { wrapper: createSynnaxWrapper({ client: local }) },
      );
      await expect.poll(() => triggerText(c.container)).toContain(ch.name);
      expect(triggerText(c.container)).not.toContain(folder.handle);
      release();
      await expect.poll(() => triggerText(c.container)).toContain(folder.handle);
    });

    it("should show the folders of a selected channel that the list leaves out", async () => {
      const folder = await createChannelGroup(client);
      const [ch, other] = await Promise.all([
        newVirtualChannel(client, folder),
        newVirtualChannel(client),
      ]);
      const c = await render(
        <Channel.SelectSingle
          value={ch.key}
          onChange={vi.fn()}
          query={{ where: { key: { in: [other.key] } } }}
        />,
        { wrapper: Wrapper },
      );
      const trigger = queryTrigger(c.container);
      if (trigger == null) throw new Error("the select has no trigger");
      await clickInPage(trigger);
      await expect.element(page.getByText(other.name, { exact: true })).toBeVisible();
      const row = page.getByRole("option", { name: new RegExp(ch.name) });
      await expect.element(row.getByText(folder.handle, { exact: true })).toBeVisible();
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
      const ch = await newVirtualChannel(client, folder);
      const c = await render(
        <div style={{ width: "220px" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => queryTrigger(c.container);
      await expect
        .poll(() => trigger()?.querySelector(`.${FOLDER_CLASS}`))
        .not.toBeNull();
      const label = trigger()?.querySelector<HTMLElement>(".lyra-select__label");
      expect(label?.textContent).toEqual(ch.name);
      expect(label?.clientWidth).toBeGreaterThan(0);
      expect(label?.scrollWidth).toBeLessThanOrEqual(label?.clientWidth ?? 0);
      const el = trigger();
      expect(el?.scrollWidth).toBeLessThanOrEqual(el?.clientWidth ?? 0);
    });

    it("should show the folders right after the name in a wide trigger", async () => {
      const folder = await createChannelGroup(client);
      const ch = await newVirtualChannel(client, folder);
      const c = await render(
        <div style={{ width: "600px" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => queryTrigger(c.container);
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
      const ch = await newVirtualChannel(client, folder);
      const c = await render(
        <div style={{ display: "inline-flex" }}>
          <Channel.SelectSingle value={ch.key} onChange={vi.fn()} />
        </div>,
        { wrapper: Wrapper },
      );
      const trigger = () => queryTrigger(c.container);
      await expect.poll(() => trigger()?.textContent ?? "").toContain(ch.name);
      const end = trigger()?.querySelector<HTMLElement>(
        ".lyra-select-single-trigger__end",
      );
      expect(end?.clientWidth).toEqual(0);
    });

    it("should show the folders of each channel in a multiple select", async () => {
      const folder = await createChannelGroup(client);
      const ch = await newVirtualChannel(client, folder);
      const c = await render(
        <Channel.SelectMultiple
          value={[]}
          onChange={vi.fn()}
          query={{ where: { key: { in: [ch.key] } } }}
        />,
        { wrapper: Wrapper },
      );
      await clickInPage(c.getByRole("button"));
      await expectFolder(folder.handle);
    });
  });

  describe("search by point", () => {
    it("should find a channel by its device and its port, and show both", async () => {
      const client = createTestClient();
      const name = uniqueName("daq");
      const { channel: ch } = await newPortChannel(client, name, "AIN2");
      const c = await render(<Channel.SelectSingle value={0} onChange={vi.fn()} />, {
        wrapper: createSynnaxWrapper({ client }),
      });
      await clickInPage(c.getByRole("button"));
      await fillInPage(page.getByPlaceholder(/search/i), `ain2 ${name}`);
      const option = page.getByRole("option");
      await expect.element(option).toHaveTextContent(`${ch.name}${name} AIN2`);
      const point = option.element().querySelector(`.${FOLDER_CLASS}`);
      const colors = [point, ...(point?.children ?? [])].map(
        (el) => el && computed(el, "color"),
      );
      expect(new Set(colors).size).toBe(1);
    });

    it("should cut the device before the port in a narrow place", async () => {
      const client = createTestClient();
      const name = uniqueName("a_very_long_name_of_a_device");
      const { channel: ch } = await newPortChannel(client, name, "AIN2");
      const c = await render(
        <div style={{ display: "flex", width: 120 }} data-testid="place">
          <Channel.MatchedPoint channel={ch} term={`${name} ain2`} />
        </div>,
        { wrapper: createSynnaxWrapper({ client }) },
      );
      const port = c.getByText("AIN2", { exact: true });
      await expect.element(port).toBeVisible();
      const edge = c.getByTestId("place").element().getBoundingClientRect().right;
      expect(port.element().getBoundingClientRect().right).toBeLessThanOrEqual(edge);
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
      await clickInPage(c.getByRole("button"));
      const search = page.getByPlaceholder(/search/i);
      await fillInPage(search, term);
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
    const TARGET = "Target";
    interface DropProps {
      onChange: Mock;
      triggerProps: { "aria-label": string };
    }
    // Like a line plot axis, the select hides the channels that a plot cannot draw.
    const NUMERIC: Channel.ListQuery = {
      where: { not: { dataType: { in: [DataType.STRING, DataType.JSON] } } },
    };
    const isNumeric = (ch: channel.Channel): boolean => !ch.dataType.isVariable;
    // Like the Sift selects, the select hides calculated channels.
    const isStored = (ch: channel.Channel): boolean => !ch.calculated;

    // The client checks a list query from its cache once it holds the keys of the
    // built-in channels, which it reads after it connects.
    const createReadyClient = async (): Promise<Synnax> => {
      const client = createTestClient();
      const send = spyOnSend(client);
      await expect.poll(() => builtinsFetches(send).length).toBeGreaterThan(0);
      await builtinsFetches(send)[0];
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
        await expect.element(every).toHaveAttribute("data-droppable");
      };
      const element = page.getByRole("button", { name: TARGET }).element();
      const drop = () => fireEvent.drop(element, { dataTransfer: new DataTransfer() });
      return { client, numeric, text, drag, drop, element };
    };

    it.each<[string, (props: DropProps) => ReactElement]>([
      [
        "a multiple select's query",
        (props) => <Channel.SelectMultiple value={[]} query={NUMERIC} {...props} />,
      ],
      [
        "a single select's query",
        (props) => <Channel.SelectSingle value={0} query={NUMERIC} {...props} />,
      ],
      [
        "a select's filter",
        (props) => <Channel.SelectMultiple value={[]} filter={isNumeric} {...props} />,
      ],
    ])("should refuse a channel that %s hides", async (_, select) => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        select({ onChange, triggerProps: { "aria-label": TARGET } }),
      );
      await drag([text.key]);
      expect(element).not.toHaveAttribute("data-droppable");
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
      expect(element).toHaveAttribute("data-droppable");
      drop();
      expect(onChange).toHaveBeenCalledExactlyOnceWith(
        [numeric.key],
        expect.anything(),
      );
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
      const calculated = await newCalculatedChannel(
        creator,
        `return ${source.handle} * 2`,
        `drop_${id.create()}`,
      );
      // A fetch without statuses caches a calculated channel with no status.
      await client.channels.retrieve([calculated.key]);
      await drag([calculated.key]);
      expect(element).not.toHaveAttribute("data-droppable");
      drop();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should take a channel when only the Core can match the select's query", async () => {
      const onChange = vi.fn();
      const { text, drag, drop, element } = await setUp(
        <Channel.SelectMultiple
          value={[]}
          onChange={onChange}
          query={{ where: { handle: { regex: "^no_channel$" } } }}
          triggerProps={{ "aria-label": TARGET }}
        />,
      );
      await drag([text.key]);
      expect(element).toHaveAttribute("data-droppable");
      drop();
      expect(onChange).toHaveBeenCalledExactlyOnceWith([text.key], expect.anything());
    });
  });
});
