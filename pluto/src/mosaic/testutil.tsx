// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Tabs } from "@synnaxlabs/lyra/tabs";
import type { ReactElement } from "react";
import { vi } from "vitest";

import { Mosaic } from "@/mosaic";

const stubRect = (el: Element, x: number, y: number, w: number, h: number): void => {
  vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
    x,
    y,
    width: w,
    height: h,
    top: y,
    bottom: y + h,
    left: x,
    right: x + w,
    toJSON: () => ({}),
  });
};

/**
 * Gives the leaf a 400x300 rect with a 32px tall strip across the top holding
 * 100px wide tabs, so cursor positions resolve to deterministic regions.
 */
export const stubLeafRects = (leaf: HTMLElement): void => {
  stubRect(leaf, 0, 0, 400, 300);
  const tabList = leaf.querySelector(Tabs.LIST_SELECTOR);
  if (tabList != null) stubRect(tabList, 0, 0, 400, 32);
  for (const [i, tab] of leaf.querySelectorAll("[data-tab-key]").entries())
    stubRect(tab, i * 100, 0, 100, 32);
};

export interface LeafTabsProps {
  nodeKey: number;
  tabs: string[];
}

/** A leaf whose tabs drag and whose strip takes tab drops. */
export const LeafTabs = ({ nodeKey, tabs }: LeafTabsProps): ReactElement => {
  const { startDrag, onDragEnd } = Mosaic.useDragTab();
  const selectorDropProps = Mosaic.useSelectorDropProps({ nodeKey, tabKeys: tabs });
  return (
    <Mosaic.Leaf nodeKey={nodeKey} data-testid={`leaf-${nodeKey}`}>
      <Tabs.Frame initialValue={tabs[0] ?? ""}>
        <Tabs.Selector {...selectorDropProps}>
          {tabs.map((tab) => (
            <Tabs.Tab
              key={tab}
              itemKey={tab}
              draggable
              onDragStart={(e) => startDrag(e, tab)}
              onDragEnd={onDragEnd}
            >
              Tab {tab}
            </Tabs.Tab>
          ))}
        </Tabs.Selector>
        {tabs.map((tab) => (
          <Tabs.Content key={tab} itemKey={tab}>
            <span>Content {tab}</span>
            <Mosaic.Shield />
          </Tabs.Content>
        ))}
      </Tabs.Frame>
    </Mosaic.Leaf>
  );
};
