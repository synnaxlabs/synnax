// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, panel, project, type resource, user } from "@synnaxlabs/client";
import {
  createPanelProject,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { computed, resolve, withMotionAsync } from "@synnaxlabs/lyra/styletest";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { map, TimeSpan, uuid } from "@synnaxlabs/x";
import {
  act,
  cleanup,
  fireEvent,
  render,
  type RenderResult,
  waitFor,
} from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import {
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import { commands, userEvent } from "vitest/browser";

import { Errors } from "@/errors";
import { Mosaic } from "@/mosaic";
import { Panel } from "@/panel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();
// writer is a second connected client used to emit changes the wrapper client
// must pick up through the action channel.
const writer = createTestClient();

// Every panel here shares one throwaway project.
let defaultProject: project.Key;
beforeAll(async () => {
  defaultProject = await createPanelProject(client);
});

const ROUND_TRIP = { timeout: 5000 };

const resourceID = (): resource.ID => ({ type: "lineplot", key: uuid.create() });

const resourceTab = (): panel.Tab => ({
  variant: "resource",
  key: uuid.create(),
  resource: resourceID(),
});

const viewTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "docs",
});

const selectorTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "selector",
});

const createPlots = async (tabs: panel.Tab[]): Promise<void> => {
  for (const tab of tabs)
    if (tab.variant === "resource")
      await client.linePlots.create({
        key: tab.resource.key,
        name: `mosaic-${tab.resource.key}`,
        project: defaultProject,
      });
};

const createPanel = async (...tabs: panel.Tab[]): Promise<panel.Panel> => {
  await createPlots(tabs);
  const created = await client.panels.create({
    name: `mosaic-${uuid.create()}`,
    project: defaultProject,
  });
  if (tabs.length > 0)
    await client.panels.dispatch(
      created.key,
      tabs.map((tab) =>
        panel.insertTabs({ tabs: [tab], targetLeaf: panel.ROOT_NODE_KEY }),
      ),
    );
  return created;
};

// contentText is what the probe displays for a tab, so specs can find a tab's content
// the way an operator would: by its visible text.
const contentText = (tab: panel.Tab): string => {
  if (tab.variant === "resource") return `${tab.resource.type}:${tab.resource.key}`;
  if (tab.type === "selector") return `empty:${tab.key}`;
  return `${tab.type}:${tab.key}`;
};

interface Recorded {
  type: string;
  resource: resource.ID | null;
}

// records captures what each tab's content probe resolved from the tab scope, so specs
// can assert content for tabs rendered into detached portals (not in the document).
const records = new Map<string, Recorded>();

// ResourceContentProbe reads a resource tab's resource ID from the surrounding tab
// scope, records it, and renders the visible content text.
const ResourceContentProbe = (): ReactElement => {
  const tabKey = Panel.useTabKey();
  const type = Panel.useTabType({});
  const resource = Panel.useTabResource({});
  records.set(tabKey, { type, resource });
  return <div>{`${resource.type}:${resource.key}`}</div>;
};

// ViewContentProbe reads a view tab's type from the surrounding tab scope, records it,
// and renders the visible content text.
const ViewContentProbe = (): ReactElement => {
  const tabKey = Panel.useTabKey();
  const type = Panel.useTabType({});
  records.set(tabKey, { type, resource: null });
  const text = type === "selector" ? `empty:${tabKey}` : `${type}:${tabKey}`;
  return <div>{text}</div>;
};

// TabContentProbe dispatches on the tab's variant before touching variant-specific
// selectors, mirroring how production renderers consume the tab scope: only a
// resource renderer reads the resource.
const TabContentProbe = (): ReactElement => {
  const variant = Panel.useTabVariant({});
  if (variant === "resource") return <ResourceContentProbe />;
  return <ViewContentProbe />;
};

// TabNameProbe reads its tab's type from the surrounding tab scope and renders a name,
// exercising the scope-based name delivery.
const TabNameProbe = (): ReactElement => {
  const type = Panel.useTabType({});
  return <span>{`name:${type}`}</span>;
};

// TabKeyNameProbe renders a per-tab clickable name from the tab key in scope, so
// gesture specs can target an individual tab's handle by its visible text.
const TabKeyNameProbe = (): ReactElement => {
  const tabKey = Panel.TabScope.use();
  return <span>{`name:${tabKey}`}</span>;
};

const children: Panel.MosaicProps["children"] = () => <TabContentProbe />;

// Bootstrap pre-warms the cache with the suspending hook alone, so the mosaic mounts
// against a cached document. Suspending inside Mosaic itself trips a React 19 dev-mode
// replay bug for hooks declared after the suspension point.
const Bootstrap = ({ panelKey }: { panelKey: panel.Key }): ReactElement => {
  Panel.useEnsure({ key: panelKey });
  return <p>loaded</p>;
};

describe("Panel.Mosaic", () => {
  let wrapper: FC<PropsWithChildren>;

  beforeEach(async () => {
    records.clear();
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  // Sets the theme tokens that a spec on a color or a size reads.
  const setLightTheme = (): void => {
    const Synnax = wrapper;
    wrapper = ({ children }) => (
      <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
        <Synnax>{children}</Synnax>
      </Theming.Provider>
    );
  };

  const CREATE_TAB_BINDINGS = { [Panel.CREATE_TAB_COMMAND]: ["Mod+T"] };

  const renderMosaic = async ({
    panelKey,
    bindings = CREATE_TAB_BINDINGS,
    Mosaic = Panel.Mosaic,
    ...props
  }: Omit<Panel.MosaicProps, "children"> & {
    panelKey: panel.Key;
    bindings?: Record<string, string[]>;
    Mosaic?: FC<Panel.MosaicProps>;
  }): Promise<RenderResult> => {
    let bootstrap!: RenderResult;
    await act(async () => {
      bootstrap = render(
        <Errors.SuspenseBoundary loading={<p>loading</p>}>
          <Bootstrap panelKey={panelKey} />
        </Errors.SuspenseBoundary>,
        { wrapper },
      );
    });
    await waitFor(() => expect(bootstrap.getByText("loaded")).toBeTruthy());
    bootstrap.unmount();

    let utils!: RenderResult;
    await act(async () => {
      utils = render(
        <Errors.SuspenseBoundary loading={<div>loading</div>}>
          <Panel.Suspended panelKey={panelKey}>
            <Shortcut.Provider bindings={bindings}>
              <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
                <Mosaic {...props}>{children}</Mosaic>
              </Tooltip.Config>
            </Shortcut.Provider>
          </Panel.Suspended>
        </Errors.SuspenseBoundary>,
        { wrapper },
      );
    });
    return utils;
  };

  /** Renders the mosaics in content under a haul, with source beside them. */
  const renderHauled = async (
    content: ReactElement,
    source?: ReactElement,
  ): Promise<RenderResult> => {
    let utils!: RenderResult;
    await act(async () => {
      utils = render(
        <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
          <Haul.Provider>
            {source}
            <Errors.SuspenseBoundary loading={<div>loading</div>}>
              {content}
            </Errors.SuspenseBoundary>
          </Haul.Provider>
        </Shortcut.Provider>,
        { wrapper },
      );
    });
    return utils;
  };

  describe("rendering", () => {
    it("should render a tab's content read from the tab scope", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());
      expect(records.get(tab.key)?.resource).toEqual(
        tab.variant === "resource" ? tab.resource : null,
      );
    });

    it("should resolve each tab's content independently", async () => {
      const resource = resourceTab();
      const view = viewTab();
      const selector = selectorTab();
      const p = await createPanel(resource, view, selector);
      const utils = await renderMosaic({ panelKey: p.key });
      // Only the selected tab's content is attached to the document; the
      // others render into detached portals and are asserted via the probe.
      await waitFor(() => expect(utils.getByText(contentText(resource))).toBeTruthy());

      expect(records.get(resource.key)?.type).toEqual("lineplot");
      expect(records.get(view.key)?.type).toEqual("docs");
      expect(records.get(view.key)?.resource).toBeNull();
      expect(records.get(selector.key)?.type).toEqual("selector");
    });

    it("should render tab names from the tab scope", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const tabName: Panel.MosaicProps["tabName"] = () => <TabNameProbe />;
      const utils = await renderMosaic({ panelKey: p.key, tabName });
      await waitFor(() => expect(utils.getByText("name:lineplot")).toBeTruthy());
    });
  });

  // tabEl finds a tab's strip handle by its data-tab-key attribute.
  const tabEl = (utils: RenderResult, key: string): HTMLElement => {
    const el = utils.container.querySelector<HTMLElement>(`[data-tab-key="${key}"]`);
    assert(el != null, `tab ${key} not found`);
    return el;
  };

  const isTabSelected = (utils: RenderResult, key: string): boolean =>
    tabEl(utils, key).getAttribute("aria-selected") === "true";

  const isTabFocused = (utils: RenderResult, key: string): boolean =>
    tabEl(utils, key).classList.contains("lyra--alt-color");

  describe("tab widths", () => {
    const SHORT = "LOX";
    const MIDDLE = "Temperatures";
    const LONG = "Pressurization test with a long plot name ".repeat(4).trim();
    const PANE_WIDTH = 560;

    // Selects the tab that is clicked, as the Console does.
    const SelectingMosaic = ({
      selected: initial,
      ...rest
    }: Panel.MosaicProps): ReactElement => {
      const [selected, setSelected] = useState(initial);
      return (
        <Panel.Mosaic
          {...rest}
          selected={selected}
          onSelect={(key) => setSelected([key])}
        />
      );
    };

    // The tab sizes are in rem, and the theme sets the size of a rem.
    beforeEach(setLightTheme);

    interface RenderedTabs {
      strip: HTMLElement;
      tabs: HTMLElement[];
      names: HTMLElement[];
      widths: () => number[];
      minWidth: number;
      maxNameWidth: number;
    }

    // renderTabs renders a tab for each name in one leaf and selects the last, unless
    // overlaid shows the last alone.
    const renderTabs = async (
      labels: string[],
      overlaid: boolean = false,
    ): Promise<RenderedTabs> => {
      const tabs = labels.map(viewTab);
      const last = tabs[tabs.length - 1];
      const p = await createPanel(...tabs);
      const Name = (): ReactElement => {
        const key = Panel.useTabKey();
        const label = labels[tabs.findIndex((tab) => tab.key === key)];
        return <Text.Text overflow="fade">{label}</Text.Text>;
      };
      const utils = await renderMosaic({
        panelKey: p.key,
        Mosaic: SelectingMosaic,
        selected: [last.key],
        overlaid: overlaid ? last.key : undefined,
        tabName: () => <Name />,
        style: { width: PANE_WIDTH, height: 300 },
      });
      const strip = await utils.findByRole("tablist");
      // The create button takes room in the strip once the user's access has loaded.
      if (!overlaid)
        await waitFor(() =>
          expect(strip.querySelector(".pluto-panel-mosaic__create")).not.toBeNull(),
        );
      const shown = (overlaid ? [last] : tabs).map(({ key }) => tabEl(utils, key));
      const token = (key: string): number =>
        parseFloat(resolve(computed(strip, key), "width"));
      return {
        strip,
        tabs: shown,
        names: shown.map((tab) => {
          const name = tab.querySelector<HTMLElement>(".lyra-text");
          assert(name != null, "tab name not found");
          return name;
        }),
        widths: () => shown.map((tab) => tab.getBoundingClientRect().width),
        minWidth: token("--pluto-tabs-tab-min-width"),
        maxNameWidth: token("--pluto-tabs-name-max-width"),
      };
    };

    const isCut = (name: HTMLElement): boolean => name.scrollWidth > name.clientWidth;

    const full = [SHORT, MIDDLE, LONG, LONG];
    const scrolling = Array.from({ length: 12 }, () => MIDDLE);

    it("should fit each tab to its name, from a smallest to a largest width", async () => {
      const { strip, names, widths, minWidth, maxNameWidth } = await renderTabs([
        SHORT,
        MIDDLE,
        LONG,
      ]);
      const [short, middle, long] = widths();
      expect(short).toBe(minWidth);
      expect(middle).toBeGreaterThan(short);
      expect(long).toBeGreaterThan(middle);
      expect(names.map(isCut)).toEqual([false, false, true]);
      expect(names[2].getBoundingClientRect().width).toBeCloseTo(maxNameWidth, 1);
      expect(strip.scrollWidth).toBe(strip.clientWidth);
    });

    it("should fade a name longer than its tab", async () => {
      const { names } = await renderTabs([SHORT, LONG]);
      await withMotionAsync(
        async () =>
          await expect
            .poll(() => computed(names[1], "mask-image"))
            .toContain("gradient"),
      );
    });

    it("should cut the longest names of a full strip first", async () => {
      const roomy = (await renderTabs([SHORT, MIDDLE, LONG])).widths();
      cleanup();
      const { strip, tabs, names, widths } = await renderTabs(full);
      const [short, middle, first, second] = widths();
      expect(short).toBeCloseTo(roomy[0], 1);
      expect(middle).toBeCloseTo(roomy[1], 1);
      expect(first).toBeLessThan(roomy[2]);
      expect(second).toBeCloseTo(first, 1);
      expect(names.map(isCut)).toEqual([false, false, true, true]);
      expect(strip.scrollWidth).toBe(strip.clientWidth);
      // The cut names take all the room up to the create button.
      const cap = strip.querySelector(".pluto-panel-mosaic__cap");
      assert(cap != null, "cap not found");
      const [, , third, last] = tabs.map((tab) => tab.getBoundingClientRect());
      expect(cap.getBoundingClientRect().left - last.right).toBeCloseTo(
        last.left - third.right,
        0,
      );
    });

    it("should scroll once the tabs reach their smallest widths", async () => {
      const { strip, widths, minWidth } = await renderTabs(scrolling);
      widths().forEach((width) => expect(width).toBe(minWidth));
      expect(strip.scrollWidth).toBeGreaterThan(strip.clientWidth);
    });

    it.each([
      ["with room", [SHORT, MIDDLE, LONG]],
      ["that is full", full],
      ["that scrolls", scrolling],
    ])("should change no width on a click in a strip %s", async (_, labels) => {
      const { tabs, names, widths } = await renderTabs(labels);
      // The box of each name, and the text in it, which can be wider than the box.
      const nameWidths = (): number[] =>
        names.flatMap((name) => {
          const text = document.createRange();
          text.selectNodeContents(name);
          return [name, text].map((el) => el.getBoundingClientRect().width);
        });
      const before = [...widths(), ...nameWidths()];
      for (const tab of [tabs[0], tabs[tabs.length - 1], tabs[1]]) {
        await clickInPage(tab);
        await waitFor(() => expect(tab.getAttribute("aria-selected")).toBe("true"));
        [...widths(), ...nameWidths()].forEach((width, i) =>
          expect(width).toBeCloseTo(before[i], 1),
        );
      }
    });

    it("should keep the width of a tab in focus mode", async () => {
      const [, inStrip] = (await renderTabs([SHORT, MIDDLE])).widths();
      cleanup();
      const { widths } = await renderTabs([SHORT, MIDDLE], true);
      expect(widths()[0]).toBeCloseTo(inStrip, 1);
    });

    it.each([
      ["create", false],
      ["overlaid-exit", true],
    ])("should keep the %s button at the end of the strip", async (part, overlaid) => {
      const { strip } = await renderTabs([SHORT], overlaid);
      const button = strip.querySelector(`.pluto-panel-mosaic__${part}`);
      assert(button != null, "button not found");
      const end =
        strip.getBoundingClientRect().right -
        parseFloat(computed(strip, "padding-right"));
      expect(button.getBoundingClientRect().right).toBeCloseTo(end, 0);
    });
  });

  // splitPanel arranges the four tabs into two leaves: [a1, a2] on the left and
  // [b1, b2] on the right.
  const splitPanel = async (
    a1: panel.Tab,
    a2: panel.Tab,
    b1: panel.Tab,
    b2: panel.Tab,
  ): Promise<panel.Panel> => {
    const p = await createPanel(a1, a2, b1, b2);
    await client.panels.dispatch(p.key, [
      panel.moveTab({
        key: b1.key,
        targetLeaf: panel.ROOT_NODE_KEY,
        location: "right",
      }),
    ]);
    await client.panels.dispatch(p.key, [
      panel.moveTab({
        key: b2.key,
        targetLeaf: panel.childNodeKey(panel.ROOT_NODE_KEY, "last"),
      }),
    ]);
    return p;
  };

  describe("selection", () => {
    it("should select the tab named in selected", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [b.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b))).toBeTruthy());
      expect(utils.queryByText(contentText(a))).toBeNull();
      expect(isTabSelected(utils, b.key)).toBe(true);
      expect(isTabSelected(utils, a.key)).toBe(false);
    });

    it("should select each leaf's own selected tab", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      // Both leaves show their own selected tab, so both are attached to the document.
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      expect(utils.getByText(contentText(a2))).toBeTruthy();
      expect(utils.queryByText(contentText(a1))).toBeNull();
      expect(utils.queryByText(contentText(b1))).toBeNull();
      expect(isTabSelected(utils, a2.key)).toBe(true);
      expect(isTabSelected(utils, b2.key)).toBe(true);
    });

    // A selection that disagrees with the tree happens only transiently, before the
    // owning window's reconcile lands. The leaf must still render content.
    it("should render a leaf's first tab when no selection is provided", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryByText(contentText(b))).toBeNull();
    });

    it("should render a leaf's first tab when selected names a vanished tab", async () => {
      const a = resourceTab();
      const removed = resourceTab();
      const p = await createPanel(a);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [removed.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
    });

    it("should render a leaf's first tab when none of its tabs is selected", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b1))).toBeTruthy());
      expect(isTabSelected(utils, a2.key)).toBe(true);
      expect(isTabSelected(utils, b2.key)).toBe(false);
    });
  });

  describe("focus", () => {
    it("should color only the first selected tab as focused", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      expect(isTabFocused(utils, a2.key)).toBe(true);
      expect(isTabFocused(utils, b2.key)).toBe(false);
      expect(isTabFocused(utils, a1.key)).toBe(false);
    });

    // Focus comes only from the supplied selection head: a leaf's fallback tab
    // renders content but must not be colored focused.
    it("should not focus a leaf's fallback tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(isTabFocused(utils, a.key)).toBe(false);
    });
  });

  describe("flash", () => {
    beforeEach(setLightTheme);

    const flashes = (el: Element): HTMLElement[] =>
      Array.from(el.querySelectorAll<HTMLElement>(".pluto-panel-mosaic__flash"));

    // A flash and the box it covers have the same edges.
    const expectCovers = (flash: HTMLElement, el: Element): void => {
      const { left, top, width, height } = el.getBoundingClientRect();
      const b = flash.getBoundingClientRect();
      expect(b.left).toBeCloseTo(left, 0);
      expect(b.top).toBeCloseTo(top, 0);
      expect(b.width).toBeCloseTo(width, 0);
      expect(b.height).toBeCloseTo(height, 0);
    };

    it("should cover the tab and its leaf, and no other", async () => {
      const [a1, a2, b1, b2] = Array.from({ length: 4 }, viewTab);
      const p = await splitPanel(a1, a2, b1, b2);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b1.key],
        flashing: { tabKey: a2.key, count: 1 },
      });
      await waitFor(() => expect(utils.getByText(contentText(a2))).toBeTruthy());
      const tab = tabEl(utils, a2.key);
      const leaf = tab.closest(".pluto-mosaic__leaf");
      assert(leaf != null, "leaf not found");
      const [onTab, onLeaf, ...rest] = flashes(utils.container);
      expect(rest).toHaveLength(0);
      expect(tab.contains(onTab)).toBe(true);
      expectCovers(onTab, tab);
      expect(leaf.contains(onLeaf)).toBe(true);
      expectCovers(onLeaf, leaf);
      expect(computed(onTab, "background-color")).toBe(
        resolve("var(--pluto-primary-z-35)", "background-color"),
      );
      [onTab, onLeaf].forEach((el) => {
        expect(computed(el, "box-shadow")).toContain("inset");
        expect(computed(el, "pointer-events")).toBe("none");
      });
    });

    it("should cover the tab and the frame of a tab in focus mode", async () => {
      const tab = viewTab();
      const p = await createPanel(tab, viewTab());
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [tab.key],
        overlaid: tab.key,
        flashing: { tabKey: tab.key, count: 1 },
      });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());
      const [onTab, onLeaf] = flashes(utils.container);
      expectCovers(onTab, tabEl(utils, tab.key));
      const frame = utils.container.querySelector(".pluto-panel-mosaic__overlaid-leaf");
      assert(frame != null, "frame not found");
      expectCovers(onLeaf, frame);
    });

    // Renders a mosaic whose flash the spec sets after the mount.
    const renderFlashing = async (props: Parameters<typeof renderMosaic>[0]) => {
      let set!: (flashing: Panel.MosaicFlash) => void;
      const FlashingMosaic = (rest: Panel.MosaicProps): ReactElement => {
        const [flashing, setFlashing] = useState<Panel.MosaicFlash>();
        set = setFlashing;
        return <Panel.Mosaic {...rest} flashing={flashing} />;
      };
      const utils = await renderMosaic({ ...props, Mosaic: FlashingMosaic });
      const flash = (flashing: Panel.MosaicFlash): Promise<void> =>
        act(async () => set(flashing));
      return { utils, flash };
    };

    it("should start again when the tab flashes before the last flash ended", async () => {
      const tab = viewTab();
      const p = await createPanel(tab);
      await withMotionAsync(async () => {
        const { utils, flash } = await renderFlashing({
          panelKey: p.key,
          selected: [tab.key],
        });
        const animations = (): Animation[] =>
          flashes(utils.container).flatMap((el) => el.getAnimations());
        await flash({ tabKey: tab.key, count: 1 });
        const first = animations();
        expect(first).toHaveLength(2);
        first.forEach((animation) => {
          animation.pause();
          animation.currentTime = 600;
        });
        await flash({ tabKey: tab.key, count: 2 });
        const second = animations();
        expect(second).toHaveLength(2);
        second.forEach((animation) =>
          expect(Number(animation.currentTime)).toBeLessThan(600),
        );
      });
    });

    it("should fade, then report its end once", async () => {
      const tab = viewTab();
      const p = await createPanel(tab);
      const onFlashEnd = vi.fn();
      await withMotionAsync(async () => {
        const utils = await renderMosaic({
          panelKey: p.key,
          selected: [tab.key],
          flashing: { tabKey: tab.key, count: 1 },
          onFlashEnd,
        });
        await waitFor(() => expect(onFlashEnd).toHaveBeenCalled(), ROUND_TRIP);
        // Both halves end in one frame.
        await new Promise(requestAnimationFrame);
        expect(onFlashEnd).toHaveBeenCalledTimes(1);
        flashes(utils.container).forEach((el) =>
          expect(computed(el, "opacity")).toBe("0"),
        );
      });
    });

    it("should hold with no fade, then end, with reduced motion", async () => {
      await commands.emulateReducedMotion(true);
      onTestFinished(() => commands.emulateReducedMotion(false));
      const tab = viewTab();
      const p = await createPanel(tab);
      const onFlashEnd = vi.fn();
      await withMotionAsync(async () => {
        const utils = await renderMosaic({
          panelKey: p.key,
          selected: [tab.key],
          flashing: { tabKey: tab.key, count: 1 },
          onFlashEnd,
        });
        const [onTab] = flashes(utils.container);
        const [animation] = onTab.getAnimations();
        const { duration } = animation.effect!.getComputedTiming();
        animation.currentTime = Number(duration) * 0.9;
        expect(computed(onTab, "opacity")).toBe("1");
        await waitFor(() => expect(onFlashEnd).toHaveBeenCalled(), ROUND_TRIP);
      });
    });

    it("should scroll its tab into a strip that scrolls", async () => {
      const tabs = Array.from({ length: 12 }, viewTab);
      const [first] = tabs;
      const p = await createPanel(...tabs);
      const { utils, flash } = await renderFlashing({
        panelKey: p.key,
        selected: [first.key],
        style: { width: 560, height: 300 },
      });
      await waitFor(() => expect(utils.getByText(contentText(first))).toBeTruthy());
      const strip = utils.getByRole("tablist");
      strip.scrollLeft = strip.scrollWidth;
      expect(strip.scrollLeft).toBeGreaterThan(0);
      await flash({ tabKey: first.key, count: 1 });
      const { left } = tabEl(utils, first.key).getBoundingClientRect();
      // A scroll position is a whole pixel, and a tab can start between two.
      expect(left).toBeGreaterThan(strip.getBoundingClientRect().left - 1);
    });
  });

  describe("mark", () => {
    beforeEach(setLightTheme);

    const held = (el: Element): HTMLElement[] =>
      Array.from(el.querySelectorAll<HTMLElement>(".pluto-panel-mosaic__flash--held"));

    // Renders a mosaic whose mark the spec sets after the mount.
    const renderMarked = async (props: Parameters<typeof renderMosaic>[0]) => {
      let set!: (marked: panel.TabKey | undefined) => void;
      const MarkedMosaic = (rest: Panel.MosaicProps): ReactElement => {
        const [marked, setMarked] = useState<panel.TabKey>();
        set = setMarked;
        return <Panel.Mosaic {...rest} marked={marked} />;
      };
      const utils = await renderMosaic({ ...props, Mosaic: MarkedMosaic });
      const mark = (marked: panel.TabKey | undefined): Promise<void> =>
        act(async () => set(marked));
      return { utils, mark };
    };

    it("should hold the look of a flash on the tab and its leaf, with no motion", async () => {
      const [a1, a2, b1, b2] = Array.from({ length: 4 }, viewTab);
      const p = await splitPanel(a1, a2, b1, b2);
      await withMotionAsync(async () => {
        const utils = await renderMosaic({
          panelKey: p.key,
          selected: [a2.key, b1.key],
          marked: a2.key,
        });
        await waitFor(() => expect(utils.getByText(contentText(a2))).toBeTruthy());
        const tab = tabEl(utils, a2.key);
        const leaf = tab.closest(".pluto-mosaic__leaf");
        assert(leaf != null, "leaf not found");
        const [onTab, onLeaf, ...rest] = held(utils.container);
        expect(rest).toHaveLength(0);
        expect(tab.contains(onTab)).toBe(true);
        expect(leaf.contains(onLeaf)).toBe(true);
        expect(computed(onTab, "background-color")).toBe(
          resolve("var(--pluto-primary-z-35)", "background-color"),
        );
        [onTab, onLeaf].forEach((el) => {
          expect(el.getAnimations()).toHaveLength(0);
          expect(computed(el, "opacity")).toBe("1");
          expect(computed(el, "pointer-events")).toBe("none");
        });
      });
    });

    it("should mark a tab its leaf hides on the tab alone", async () => {
      const [a1, a2] = Array.from({ length: 2 }, viewTab);
      const p = await createPanel(a1, a2);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a1.key],
        marked: a2.key,
      });
      await waitFor(() => expect(utils.getByText(contentText(a1))).toBeTruthy());
      const marks = held(utils.container);
      expect(marks).toHaveLength(1);
      expect(tabEl(utils, a2.key).contains(marks[0])).toBe(true);
    });

    it("should clear when the mark ends", async () => {
      const tab = viewTab();
      const p = await createPanel(tab);
      const { utils, mark } = await renderMarked({
        panelKey: p.key,
        selected: [tab.key],
      });
      await mark(tab.key);
      expect(held(utils.container)).toHaveLength(2);
      await mark(undefined);
      expect(held(utils.container)).toHaveLength(0);
    });

    it("should never scroll its tab into view", async () => {
      const tabs = Array.from({ length: 12 }, viewTab);
      const [first] = tabs;
      const p = await createPanel(...tabs);
      const { utils, mark } = await renderMarked({
        panelKey: p.key,
        selected: [first.key],
        style: { width: 560, height: 300 },
      });
      await waitFor(() => expect(utils.getByText(contentText(first))).toBeTruthy());
      const strip = utils.getByRole("tablist");
      strip.scrollLeft = strip.scrollWidth;
      const scrolled = strip.scrollLeft;
      expect(scrolled).toBeGreaterThan(0);
      await mark(first.key);
      expect(held(utils.container)).toHaveLength(2);
      expect(strip.scrollLeft).toBe(scrolled);
    });

    it("should show a flash over the mark", async () => {
      const tab = viewTab();
      const p = await createPanel(tab);
      await withMotionAsync(async () => {
        const utils = await renderMosaic({
          panelKey: p.key,
          selected: [tab.key],
          marked: tab.key,
          flashing: { tabKey: tab.key, count: 1 },
        });
        const all = Array.from(
          utils.container.querySelectorAll<HTMLElement>(".pluto-panel-mosaic__flash"),
        );
        expect(all).toHaveLength(4);
        expect(held(utils.container)).toHaveLength(2);
        expect(all.flatMap((el) => el.getAnimations())).toHaveLength(2);
      });
    });
  });

  describe("shortcut hints", () => {
    // The mosaic binds neither shortcut; the embedding app does. A hint that drifts
    // from the exported constant therefore advertises a key that does nothing.
    const hoverTooltip = async (el: HTMLElement): Promise<HTMLElement> => {
      await userEvent.hover(el);
      let tip!: HTMLElement;
      await waitFor(() => {
        const found = document.querySelector<HTMLElement>(".lyra-tooltip");
        if (found == null) throw new Error("tooltip did not open");
        tip = found;
      });
      return tip;
    };

    const createButtons = (utils: RenderResult): HTMLElement[] =>
      Array.from(
        utils.container.querySelectorAll<HTMLElement>(".pluto-panel-mosaic__create"),
      );

    it("should advertise create only on the leaf holding the focused tab", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      const [left, right] = createButtons(utils);

      // The right leaf's selected tab is not the selection head, so create would put
      // the new tab in the left leaf. Hinting the key here would point at the wrong
      // leaf, so the unfocused button opens no tooltip at all.
      await userEvent.hover(right);
      await expect(
        waitFor(
          () => {
            if (document.querySelector(".lyra-tooltip") == null)
              throw new Error("no tooltip yet");
          },
          { timeout: 500 },
        ),
      ).rejects.toThrow();
      await userEvent.unhover(right);

      const tip = await hoverTooltip(left);
      expect(tip.textContent?.toLowerCase()).toContain("t");
    });

    it("should open no create tooltip when the host binds no key to create", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [tab.key],
        bindings: {},
      });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());
      const [create] = createButtons(utils);
      await userEvent.hover(create);
      await expect(
        waitFor(
          () => {
            if (document.querySelector(".lyra-tooltip") == null)
              throw new Error("no tooltip yet");
          },
          { timeout: 500 },
        ),
      ).rejects.toThrow();
    });

    it("should advertise escape as the way out of focus mode", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key, overlaid: tab.key });
      const exit = utils.getByText("Exit focus").closest("button");
      if (exit == null) throw new Error("exit focus button did not render");
      const tip = await hoverTooltip(exit);
      // Control+L only enters focus mode now, so hinting it here would be a lie.
      expect(tip.textContent?.toLowerCase()).toContain("esc");
    });
  });

  describe("surgical re-renders", () => {
    // tabRenders counts how many times each tab's name rendered, so specs can assert
    // that a selection change re-renders none.
    const tabRenders = new Map<string, number>();
    const TabNameCounter = (): ReactElement => {
      const tabKey = Panel.TabScope.use();
      map.increment(tabRenders, tabKey);
      return <span>{`name:${tabKey}`}</span>;
    };
    const countingTabName: Panel.MosaicProps["tabName"] = () => <TabNameCounter />;
    const stableOnSelect = (): void => {};

    it("should re-render no tab name when the selection or the flash changes", async () => {
      tabRenders.clear();
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const make = (selected: string[], flashing?: Panel.MosaicFlash): ReactElement => (
        <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
          <Errors.SuspenseBoundary loading={<div>loading</div>}>
            <Panel.Suspended panelKey={p.key}>
              <Panel.Mosaic
                selected={selected}
                onSelect={stableOnSelect}
                tabName={countingTabName}
                flashing={flashing}
              >
                {children}
              </Panel.Mosaic>
            </Panel.Suspended>
          </Errors.SuspenseBoundary>
        </Shortcut.Provider>
      );

      let bootstrap!: RenderResult;
      await act(async () => {
        bootstrap = render(
          <Errors.SuspenseBoundary loading={<p>loading</p>}>
            <Bootstrap panelKey={p.key} />
          </Errors.SuspenseBoundary>,
          { wrapper },
        );
      });
      await waitFor(() => expect(bootstrap.getByText("loaded")).toBeTruthy());
      bootstrap.unmount();

      let utils!: RenderResult;
      await act(async () => {
        utils = render(make([a2.key, b2.key]), { wrapper });
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      const baseline = new Map(tabRenders);
      expect(baseline.size).toBe(4);

      // A focus swap changes no leaf's selection, so no leaf re-renders.
      await act(async () => {
        utils.rerender(make([b2.key, a2.key]));
      });
      expect(tabRenders).toEqual(baseline);
      expect(isTabFocused(utils, b2.key)).toBe(true);
      expect(isTabFocused(utils, a2.key)).toBe(false);

      await act(async () => {
        utils.rerender(make([b2.key, a2.key], { tabKey: b2.key, count: 1 }));
      });
      expect(tabRenders).toEqual(baseline);

      // A compiled tab reuses its name while the tabName prop is unchanged.
      await act(async () => {
        utils.rerender(make([b1.key, a2.key]));
      });
      await waitFor(() => expect(utils.getByText(contentText(b1))).toBeTruthy());
      expect(tabRenders).toEqual(baseline);
    });
  });

  describe("gestures", () => {
    it("should call onSelect when an unselected tab is clicked", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const onSelect = vi.fn();
      const tabName = vi.fn(() => <TabKeyNameProbe />);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a.key],
        onSelect,
        tabName,
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      await act(async () => {
        fireEvent.click(utils.getByText(`name:${b.key}`));
      });

      expect(onSelect).toHaveBeenCalledWith(b.key);
    });

    it("should call onSelect when a selected but unfocused tab is clicked", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const onSelect = vi.fn();
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a1.key, b1.key],
        onSelect,
      });
      await waitFor(() => expect(utils.getByText(contentText(a1))).toBeTruthy());
      expect(isTabSelected(utils, b1.key)).toBe(true);
      expect(isTabFocused(utils, b1.key)).toBe(false);

      await act(async () => {
        fireEvent.click(tabEl(utils, b1.key));
      });

      expect(onSelect).toHaveBeenCalledWith(b1.key);
    });

    it("should not call onSelect when the focused tab is clicked", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const onSelect = vi.fn();
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a1.key, b1.key],
        onSelect,
      });
      await waitFor(() => expect(utils.getByText(contentText(a1))).toBeTruthy());
      expect(isTabFocused(utils, a1.key)).toBe(true);

      await act(async () => {
        fireEvent.click(tabEl(utils, a1.key));
      });

      expect(onSelect).not.toHaveBeenCalled();
    });

    it("should remove a tab from the document when its close button is clicked", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      const closeButtons = utils.getAllByLabelText("Close");
      expect(closeButtons).toHaveLength(2);
      await act(async () => {
        fireEvent.click(closeButtons[0]);
      });

      // Closing the rendered tab falls the leaf back to its remaining sibling.
      await waitFor(() => expect(utils.queryByText(contentText(a))).toBeNull());
      await waitFor(() => expect(utils.getByText(contentText(b))).toBeTruthy());
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, a.key)).toBeUndefined();
        expect(panel.findTab(fetched.root, b.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should insert and select a fresh contentless tab from the add button", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const onSelect = vi.fn();
      const onCreateTab = (): panel.NewTab => ({
        variant: "view",
        type: "selector",
      });
      const utils = await renderMosaic({ panelKey: p.key, onSelect, onCreateTab });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      await act(async () => {
        fireEvent.click(utils.container.querySelector(".lyra-icon--add")!);
      });

      await waitFor(() => expect(onSelect).toHaveBeenCalledTimes(1));
      const newKey = onSelect.mock.calls[0][0] as string;
      // The harness doesn't route onSelect into a selected prop, so the new
      // tab renders into a detached portal; assert through the probe.
      await waitFor(() => expect(records.get(newKey)).toBeDefined());
      expect(records.get(newKey)?.type).toEqual("selector");
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, newKey)).toBeDefined();
      }, ROUND_TRIP);
    });

    const Messages = (): ReactElement => (
      <>
        {Status.useNotifications().statuses.map(({ key, message, description }) => (
          <span key={key}>{`${message}: ${description}`}</span>
        ))}
      </>
    );

    /** Renders the panel, and drops a tab-create item with the key on its one leaf. */
    const dropOnLeaf = async (
      panelKey: panel.Key,
      key: string,
      props: Omit<Panel.MosaicProps, "children">,
    ): Promise<RenderResult> => {
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(key)];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      const utils = await renderHauled(
        <Panel.Suspended panelKey={panelKey}>
          <Panel.Mosaic {...props}>{children}</Panel.Mosaic>
        </Panel.Suspended>,
        <>
          <DragSource />
          <Messages />
        </>,
      );
      // The add button shows once edit access resolves, which the drop needs.
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      const leaf = utils.container.querySelector(".pluto-mosaic__leaf")!;
      const b = leaf.getBoundingClientRect();
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.drop(leaf, {
          clientX: b.left + b.width / 2,
          clientY: b.top + b.height / 2,
          dataTransfer: new DataTransfer(),
        });
      });
      return utils;
    };

    const tabsOf = async (key: panel.Key): Promise<panel.Tab[]> =>
      panel.tabs((await client.panels.retrieve(key)).root);

    it("should open a dropped tab only once its promise resolves", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const added = resourceTab();
      await createPlots([added]);
      const resolved = Promise.withResolvers<panel.NewTab>();
      const onSelect = vi.fn();
      await dropOnLeaf(p.key, "dropped", {
        onSelect,
        resolveDroppedTab: () => resolved.promise,
      });
      expect(onSelect).not.toHaveBeenCalled();
      expect(await tabsOf(p.key)).toHaveLength(1);
      await act(async () => resolved.resolve(added));
      await waitFor(() => expect(onSelect).toHaveBeenCalledExactlyOnceWith(added.key));
      await waitFor(
        async () => expect(await tabsOf(p.key)).toContainEqual(added),
        ROUND_TRIP,
      );
    });

    it.each([
      [
        "throws",
        () => {
          throw new Error("no room for it");
        },
      ],
      ["rejects", async () => await Promise.reject(new Error("no room for it"))],
    ])(
      "should open no tab and show why when resolveDroppedTab %s",
      async (_, resolveDroppedTab) => {
        const p = await createPanel(resourceTab());
        const onSelect = vi.fn();
        const utils = await dropOnLeaf(p.key, "dropped", {
          onSelect,
          resolveDroppedTab,
        });
        expect(
          await utils.findByText("Failed to open tab: No room for it"),
        ).toBeTruthy();
        expect(onSelect).not.toHaveBeenCalled();
        expect(await tabsOf(p.key)).toHaveLength(1);
      },
    );

    // The document keeps one tab per resource, so a dropped resource that is already
    // open lands as the existing tab, and that tab is the one to select. With the tab
    // already in focus, the drop is reported as a reopen.
    it.each([
      ["select the existing tab", false],
      ["report a reopen of the tab in focus", true],
    ])("should %s when a dropped resource is already open", async (_, inFocus) => {
      const id = resourceID();
      const open: panel.Tab = { variant: "resource", key: uuid.create(), resource: id };
      const p = await createPanel(open, resourceTab());
      const onSelect = vi.fn();
      const onReopen = vi.fn();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      await dropOnLeaf(p.key, raw, {
        selected: inFocus ? [open.key] : undefined,
        onSelect,
        onReopen,
        resolveDroppedTab,
      });

      const [called, other] = inFocus ? [onReopen, onSelect] : [onSelect, onReopen];
      await waitFor(() => expect(called).toHaveBeenCalledExactlyOnceWith(open.key));
      expect(other).not.toHaveBeenCalled();
    });

    // Content renders through a portal, so a yielding drag over it never reaches the
    // leaf. The content itself opens the tab beside its own.
    it("should open a yielding tab dropped on the content of a tab", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      const content = utils.container.querySelector(
        ".pluto-panel-mosaic__content-drop",
      );
      if (content == null) throw new Error("no tab content");
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.drop(content, { dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should split the pane when a yielding tab drops near an edge of a tab's content", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = async (
        key: string,
      ): Promise<panel.NewTab | undefined> =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      if (shown.variant !== "resource") throw new Error("not a resource tab");
      const content = await utils.findByText(
        `${shown.resource.type}:${shown.resource.key}`,
      );
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
      });
      // The content's own drop target marks itself droppable while the drag is over.
      const target = await waitFor(() => {
        const el = content.closest("[data-droppable]");
        expect(el).not.toBeNull();
        return el!;
      });
      const b = target.getBoundingClientRect();
      const edge = { clientX: b.right - 2, clientY: b.top + b.height / 2 };
      await act(async () => {
        fireEvent.dragEnter(content);
        fireEvent.dragOver(content, { ...edge, screenX: 1, screenY: 1 });
      });
      expect(document.querySelector('[data-drop-location="right"]')).not.toBeNull();
      await act(async () => {
        fireEvent.drop(content, { ...edge, dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(fetched.root.variant).toEqual("split");
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
        expect(panel.findTab(fetched.root, shown.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should hide the mask while a target in the content takes the drag", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const raw = JSON.stringify(resourceID());
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      // Takes every drag without marking itself, as a schematic canvas does.
      const InnerTarget = (): ReactElement => {
        const dropProps = Haul.useDrop({
          type: "inner",
          canDrop: () => true,
          onDrop: ({ items }) => items,
        });
        return <div {...dropProps}>inner target</div>;
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic>
                    {() => (
                      <div>
                        <span>bare content</span>
                        <InnerTarget />
                      </div>
                    )}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      const bare = await utils.findByText("bare content");
      const inner = utils.getByText("inner target");
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.dragEnter(bare);
        fireEvent.dragOver(bare, { screenX: 1, screenY: 1 });
      });
      expect(document.querySelector("[data-drop-location]")).not.toBeNull();
      await act(async () => {
        fireEvent.dragEnter(inner);
        fireEvent.dragOver(inner, { screenX: 2, screenY: 2 });
      });
      expect(document.querySelector("[data-drop-location]")).toBeNull();
    });

    describe("a drag that starts in the content of a tab", () => {
      /** Renders two panes, and drags a row out of the content of the first. */
      const dragRow = async () => {
        const [list, other] = [viewTab(), resourceTab()];
        const p = await createPanel(list, other);
        await client.panels.dispatch(
          p.key,
          panel.splitTab({ key: other.key, direction: "x" }),
        );
        const id = resourceID();
        const raw = JSON.stringify(id);
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        const resolveDroppedTab = vi.fn((key: string): panel.NewTab | undefined =>
          key === raw ? { variant: "resource", resource: id } : undefined,
        );
        const Row = (): ReactElement => {
          const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-row" });
          return (
            <div
              draggable
              onDragStart={(event) => startDrag({ event, items, preview: null })}
              onDragEnd={(event) => onDragEnd(event.nativeEvent)}
            >
              row
            </div>
          );
        };
        const Content = (): ReactElement =>
          Panel.useTabKey() === list.key ? <Row /> : <TabContentProbe />;
        let utils!: RenderResult;
        await act(async () => {
          utils = render(
            <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
              <Haul.Provider>
                <Errors.SuspenseBoundary loading={<div>loading</div>}>
                  <Panel.Suspended panelKey={p.key}>
                    <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                      {() => <Content />}
                    </Panel.Mosaic>
                  </Panel.Suspended>
                </Errors.SuspenseBoundary>
              </Haul.Provider>
            </Shortcut.Provider>,
            { wrapper },
          );
        });
        const contentOf = (el: HTMLElement): HTMLElement => {
          const content = el.closest<HTMLElement>(".pluto-panel-mosaic__content-drop");
          assert(content != null);
          return content;
        };
        const row = await utils.findByText("row");
        const own = contentOf(row);
        const beside = contentOf(await utils.findByText(contentText(other)));
        const start = () => {
          fireEvent.dragStart(row, { dataTransfer: new DataTransfer() });
          fireEvent.dragEnter(own);
        };
        const isOpen = async () => {
          const { root } = await client.panels.retrieve(p.key);
          return panel.findTabByResource(root, id) != null;
        };
        start();
        return { row, own, beside, start, isOpen, resolveDroppedTab };
      };

      it("should open its tab in another pane, and nothing when it drops back", async () => {
        const { row, own, beside, start, isOpen, resolveDroppedTab } = await dragRow();
        expect(beside.hasAttribute("data-droppable")).toBe(true);
        expect(own.hasAttribute("data-droppable")).toBe(false);
        expect(own.hasAttribute("data-drag-over")).toBe(false);
        fireEvent.dragLeave(own, { relatedTarget: beside });
        fireEvent.dragEnter(beside);
        expect(beside.hasAttribute("data-drag-over")).toBe(true);
        fireEvent.dragLeave(beside, { relatedTarget: own });
        fireEvent.dragEnter(own);
        expect(own.hasAttribute("data-drag-over")).toBe(false);
        fireEvent.drop(own, { dataTransfer: new DataTransfer() });
        fireEvent.dragEnd(row, { dataTransfer: new DataTransfer() });
        expect(resolveDroppedTab).not.toHaveBeenCalled();
        start();
        fireEvent.drop(beside, { dataTransfer: new DataTransfer() });
        await waitFor(async () => expect(await isOpen()).toBe(true), ROUND_TRIP);
      });
    });

    it("should open a tab dropped on the new tab button of a leaf", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      const button = await waitFor(() => {
        const el = utils.container.querySelector(".pluto-panel-mosaic__create");
        if (el == null) throw new Error("no new tab button");
        return el;
      });
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
      });
      expect(button.hasAttribute("data-droppable")).toBe(true);
      fireEvent.dragEnter(button);
      expect(button.hasAttribute("data-drag-over")).toBe(true);
      await act(async () => {
        fireEvent.drop(button, { dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
      }, ROUND_TRIP);
    });
  });

  describe("context menu", () => {
    // ExtraMenuProbe renders the tab key the menu resolved from the surrounding tab
    // scope, so specs can assert that extras are scoped to the right-clicked tab.
    const ExtraMenuProbe = (): ReactElement => {
      const tabKey = Panel.useOptionalTabKey();
      return <span>{`extra:${tabKey ?? "none"}`}</span>;
    };

    const contextMenu: Panel.MosaicProps["contextMenu"] = ({ keys }) =>
      keys.length === 0 ? (
        <ExtraMenuProbe />
      ) : (
        <>
          <Panel.CloseTabMenuItem />
          <Panel.SplitTabMenuItems />
          <ExtraMenuProbe />
        </>
      );

    // Renders a panel of the tabs with the first selected, and right-clicks the last.
    const openMenu = async (...tabs: panel.Tab[]) => {
      const p = await createPanel(...tabs);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [tabs[0].key],
        tabName: () => <TabKeyNameProbe />,
        contextMenu,
      });
      await waitFor(() => expect(utils.getByText(contentText(tabs[0]))).toBeTruthy());
      fireEvent.contextMenu(utils.getByText(`name:${tabs[tabs.length - 1].key}`));
      await waitFor(() => expect(utils.getByText("Close")).toBeTruthy());
      return { p, utils };
    };

    it("should scope the menu to the right-clicked tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { utils } = await openMenu(a, b);

      expect(utils.getByText(`extra:${b.key}`)).toBeTruthy();
    });

    it("should close the right-clicked tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { p, utils } = await openMenu(a, b);

      await clickInPage(utils.getByText("Close"));

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, b.key)).toBeUndefined();
        expect(panel.findTab(fetched.root, a.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should split the right-clicked tab into a new leaf", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { p, utils } = await openMenu(a, b);

      await clickInPage(utils.getByText("Split horizontally"));

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(fetched.root.variant).toEqual("split");
      }, ROUND_TRIP);
    });

    it("should omit split items for a tab that cannot be split", async () => {
      const a = resourceTab();
      const { utils } = await openMenu(a);

      expect(utils.queryByText("Split horizontally")).toBeNull();
      expect(utils.queryByText("Split vertically")).toBeNull();
    });

    it("should render extras alone when the right-click misses every tab", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const utils = await renderMosaic({
        panelKey: p.key,
        contextMenu,
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      // Right-click the tab bar past its last tab.
      const tablist = utils.getByRole("tablist");
      const tabs = utils.getAllByRole("tab");
      const last = tabs[tabs.length - 1].getBoundingClientRect();
      const bar = tablist.getBoundingClientRect();
      await userEvent.click(tablist, {
        button: "right",
        position: { x: last.right - bar.left + 10, y: bar.height / 2 },
      });

      await waitFor(() => expect(utils.getByText("extra:none")).toBeTruthy());
      expect(utils.queryByText("Close")).toBeNull();
    });
  });

  describe("cross-client sync", () => {
    it("should render a split dispatched by another client", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryByText(contentText(b))).toBeNull();

      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [
        panel.moveTab({
          key: b.key,
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);

      // After the split each tab is its own leaf's selection, so both attach
      // to the document.
      await waitFor(() => {
        expect(utils.getByText(contentText(a))).toBeTruthy();
        expect(utils.getByText(contentText(b))).toBeTruthy();
      }, ROUND_TRIP);
    });

    it("should update a tab's content when another client sets its resource", async () => {
      const tab = selectorTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());

      const resource = { type: "lineplot", key: uuid.create() } as const;
      await client.linePlots.create({
        key: resource.key,
        name: `mosaic-${resource.key}`,
        project: defaultProject,
      });
      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [
        panel.setTabResource({ key: tab.key, resource }),
      ]);

      await waitFor(
        () => expect(utils.getByText(`${resource.type}:${resource.key}`)).toBeTruthy(),
        ROUND_TRIP,
      );
    });

    it("should drop a tab removed by another client", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.getAllByLabelText("Close")).toHaveLength(2);

      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [panel.removeTab({ key: b.key })]);

      await waitFor(
        () => expect(utils.getAllByLabelText("Close")).toHaveLength(1),
        ROUND_TRIP,
      );
      expect(utils.getByText(contentText(a))).toBeTruthy();
    });
  });

  describe("cross-panel drag", () => {
    // A browser builds a drag event with no DataTransfer unless one is given.
    const dragStart = (el: Element): boolean =>
      fireEvent.dragStart(el, { dataTransfer: new DataTransfer() });
    // A drop at the leaf's center lands in the leaf, where an edge would split it.
    const drop = (el: Element): boolean => {
      const b = el.getBoundingClientRect();
      return fireEvent.drop(el, {
        clientX: b.left + b.width / 2,
        clientY: b.top + b.height / 2,
        dataTransfer: new DataTransfer(),
      });
    };

    // Two mosaics under one Haul.Provider stand in for two windows: Drift mirrors
    // the dragging state across real windows, so both see the same haul.
    const renderPair = async (
      a: panel.Panel,
      b: panel.Panel,
      propsB: Pick<Panel.MosaicProps, "selected" | "onSelect" | "onReopen">,
    ): Promise<RenderResult> => {
      const tabName = () => <TabKeyNameProbe />;
      return await renderHauled(
        <>
          <Panel.Suspended panelKey={a.key}>
            <Panel.Mosaic tabName={tabName}>{children}</Panel.Mosaic>
          </Panel.Suspended>
          <Panel.Suspended panelKey={b.key}>
            <Panel.Mosaic tabName={tabName} {...propsB}>
              {children}
            </Panel.Mosaic>
          </Panel.Suspended>
        </>,
      );
    };

    it("should carry the source panel and the full tab on a drag", async () => {
      const tab = resourceTab();
      const a = await createPanel(tab);
      const hauled: Haul.Item[] = [];
      const DragProbe = (): null => {
        const { items } = Haul.useDraggingState();
        hauled.splice(0, hauled.length, ...items);
        return null;
      };
      const tabName = () => <TabKeyNameProbe />;
      const utils = await renderHauled(
        <Panel.Suspended panelKey={a.key}>
          <Panel.Mosaic tabName={tabName}>{children}</Panel.Mosaic>
        </Panel.Suspended>,
        <DragProbe />,
      );
      await waitFor(() => expect(utils.getByText(`name:${tab.key}`)).toBeTruthy());

      await act(async () => {
        dragStart(utils.getByText(`name:${tab.key}`));
      });

      expect(hauled).toHaveLength(1);
      expect(hauled[0].key).toEqual(tab.key);
      expect(Panel.parseTabDragPayload(hauled[0].data)).toEqual({
        panel: a.key,
        tab,
      });
    });

    it("should move a tab dropped from another panel", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const target = resourceTab();
      const a = await createPanel(moved, stays);
      const b = await createPanel(target);
      const onSelectB = vi.fn();
      const utils = await renderPair(a, b, { onSelect: onSelectB });
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      expect(leaves).toHaveLength(2);
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
        drop(leaves[1]);
      });

      // The tab is selected once it has actually landed, so the source only gives it
      // up after the insert resolves.
      await waitFor(
        () => expect(onSelectB).toHaveBeenCalledWith(moved.key),
        ROUND_TRIP,
      );
      await waitFor(async () => {
        const [srcDoc, dstDoc] = await Promise.all([
          client.panels.retrieve(a.key),
          client.panels.retrieve(b.key),
        ]);
        expect(panel.findTab(srcDoc.root, moved.key)).toBeUndefined();
        expect(panel.findTab(srcDoc.root, stays.key)).toBeDefined();
        expect(panel.findTab(dstDoc.root, moved.key)).toEqual(moved);
        expect(panel.findTab(dstDoc.root, target.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should report a reopen when the tab in focus already holds the resource", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const open: panel.Tab = { ...moved, key: uuid.create() };
      const a = await createPanel(moved, stays);
      const b = await createPanel();
      await client.panels.dispatch(b.key, panel.insertTabs({ tabs: [open] }));
      const onSelect = vi.fn();
      const onReopen = vi.fn();
      const utils = await renderPair(a, b, {
        selected: [open.key],
        onSelect,
        onReopen,
      });
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
        drop(leaves[1]);
      });

      await waitFor(
        () => expect(onReopen).toHaveBeenCalledExactlyOnceWith(open.key),
        ROUND_TRIP,
      );
      expect(onSelect).not.toHaveBeenCalled();
    });

    it("should keep a same-panel drop a plain move", async () => {
      const first = resourceTab();
      const second = resourceTab();
      const other = resourceTab();
      const a = await createPanel(first, second);
      const b = await createPanel(other);
      const utils = await renderPair(a, b, {});
      await waitFor(() => expect(utils.getByText(`name:${first.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      await act(async () => {
        dragStart(utils.getByText(`name:${first.key}`));
        drop(leaves[0]);
      });

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(a.key);
        expect(panel.findTab(fetched.root, first.key)).toBeDefined();
        expect(panel.findTab(fetched.root, second.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    // A drag fires no click, so a tab moved between leaves of one panel reaches its
    // new leaf unselected unless the drop selects it.
    it("should select a tab dropped into another leaf of the same panel", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const p = await splitPanel(moved, stays, resourceTab(), resourceTab());
      const onSelect = vi.fn();
      const utils = await renderHauled(
        <Panel.Suspended panelKey={p.key}>
          <Panel.Mosaic tabName={() => <TabKeyNameProbe />} onSelect={onSelect}>
            {children}
          </Panel.Mosaic>
        </Panel.Suspended>,
      );
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      expect(leaves).toHaveLength(2);
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
        drop(leaves[1]);
      });

      expect(onSelect).toHaveBeenCalledWith(moved.key);
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.leafTabGroups(fetched.root)).toEqual([
          [stays.key],
          expect.arrayContaining([moved.key]),
        ]);
      }, ROUND_TRIP);
    });

    // Another client can close the dragged tab before the drop lands. The move is
    // then a no-op, and naming the tab to a selection handler would name one this
    // panel no longer holds.
    it("should not select a dragged tab another client closed mid-drag", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const p = await splitPanel(moved, stays, resourceTab(), resourceTab());
      const onSelect = vi.fn();
      const utils = await renderHauled(
        <Panel.Suspended panelKey={p.key}>
          <Panel.Mosaic tabName={() => <TabKeyNameProbe />} onSelect={onSelect}>
            {children}
          </Panel.Mosaic>
        </Panel.Suspended>,
      );
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
      });
      await writer.panels.retrieve(p.key);
      await act(async () => {
        await writer.panels.dispatch(p.key, [panel.removeTab({ key: moved.key })]);
      });
      await waitFor(
        () => expect(utils.queryByText(`name:${moved.key}`)).toBeNull(),
        ROUND_TRIP,
      );

      await act(async () => {
        drop(leaves[1]);
      });
      expect(onSelect).not.toHaveBeenCalled();
    });
  });

  describe("without update permission", () => {
    let readOnly: FC<PropsWithChildren>;

    beforeEach(async () => {
      const viewer = await createTestClientWithPolicy(client, {
        name: uuid.create(),
        objects: [
          panel.TYPE_RESOURCE_ID,
          project.TYPE_RESOURCE_ID,
          user.TYPE_RESOURCE_ID,
          access.role.TYPE_RESOURCE_ID,
          access.policy.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      });
      readOnly = await createAsyncSynnaxWrapper({ client: viewer });
    });

    const renderReadOnly = async (
      props: Omit<Panel.MosaicProps, "children"> & { panelKey: panel.Key },
    ): Promise<RenderResult> => {
      wrapper = readOnly;
      return await renderMosaic(props);
    };

    it("should offer no close button on any tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryAllByLabelText("Close")).toHaveLength(0);
    });

    it("should offer no add button on any leaf", async () => {
      const p = await createPanel(resourceTab());
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() => expect(utils.container.textContent).toContain("lineplot:"));
      expect(utils.queryByLabelText("lyra-icon--add")).toBeNull();
    });

    it("should leave every tab undraggable", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const utils = await renderReadOnly({
        panelKey: p.key,
        tabName: () => <TabKeyNameProbe />,
      });
      await waitFor(() => expect(utils.getByText(`name:${a.key}`)).toBeTruthy());
      const tab = utils.getByText(`name:${a.key}`).closest(Tabs.KEY_SELECTOR);
      assert(tab != null);
      expect(tab.getAttribute("draggable")).not.toBe("true");
    });

    it("should offer no resize handle between split panes", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      await client.panels.dispatch(p.key, [
        panel.splitTab({ key: b.key, direction: "x" }),
      ]);
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() =>
        expect(utils.container.querySelectorAll(".pluto-mosaic__leaf")).toHaveLength(2),
      );
      expect(utils.container.querySelectorAll(".lyra-resize__handle")).toHaveLength(0);
    });

    it("should offer neither close nor split in the tab context menu", async () => {
      const a = resourceTab();
      const p = await createPanel(a, resourceTab());
      const utils = await renderReadOnly({
        panelKey: p.key,
        tabName: () => <TabKeyNameProbe />,
        contextMenu: () => (
          <>
            <Panel.CloseTabMenuItem />
            <Panel.SplitTabMenuItems />
          </>
        ),
      });
      await waitFor(() => expect(utils.getByText(`name:${a.key}`)).toBeTruthy());
      fireEvent.contextMenu(utils.getByText(`name:${a.key}`));
      await waitFor(() =>
        expect(document.querySelector(".lyra-menu-context")).toBeTruthy(),
      );
      expect(document.body.textContent).not.toContain("Close");
      expect(document.body.textContent).not.toContain("Split horizontally");
    });
  });
});
