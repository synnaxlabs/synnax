// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Where a group of steps sits in the Console. */
export interface Group {
  key: "mosaic" | "left" | "top";
  name: string;
}

/** One stop of the tour. The page supplies its text. */
export interface Step {
  key: string;
  title: string;
  /** The fragment that links to the step, kept from the page's earlier headings. */
  anchor: string;
  group: Group["key"];
  /** The keys that open the part, such as "Alt+C", when it has some. */
  keys?: string;
  /** The still of the Console that shows the step. */
  still: string;
  /** The regions of the still that the step highlights, as one box around them all. */
  regions: string[];
  /** Regions of another name that open the step, with the title of each. */
  hotspots?: Record<string, string>;
  /** Whether the still shows a dialog, which a selection outside of closes. */
  modal?: boolean;
}

export const GROUPS: Group[] = [
  { key: "mosaic", name: "Mosaic" },
  { key: "left", name: "Left bar" },
  { key: "top", name: "Top bar" },
];

const slug = (title: string): string => title.toLowerCase().replaceAll(" ", "-");

const part = (
  key: string,
  title: string,
  group: Group["key"],
  anchor = slug(title),
): Step => ({
  key,
  title,
  anchor,
  group,
  still: "mosaic",
  regions: [key],
});

const toolbar = (
  key: string,
  title: string,
  keys: string,
  anchor = slug(title),
): Step => ({
  key,
  title,
  anchor,
  group: "left",
  keys,
  still: key,
  regions: [key, "drawer"],
});

export const STEPS: Step[] = [
  part("mosaic", "Mosaic", "mosaic", "parts-of-the-console"),
  part("schematic", "Schematic", "mosaic"),
  part("lineplot", "Line plot", "mosaic"),
  part("editor", "Arc editor", "mosaic"),
  part("project", "Project selector", "left"),
  {
    key: "search",
    anchor: "search-and-command-palette",
    title: "Search and command palette",
    group: "left",
    still: "search",
    regions: ["search", "palette"],
    modal: true,
  },
  part("toolbars", "Toolbars", "left"),
  toolbar("channel", "Channels", "Alt+C"),
  toolbar("range", "Ranges", "Alt+R"),
  toolbar("workspace", "Projects", "Alt+W"),
  toolbar("device", "Devices", "Alt+D"),
  toolbar("task", "Tasks", "Alt+T"),
  toolbar("arc", "Arcs", "Alt+A"),
  toolbar("status", "Statuses", "Alt+S"),
  toolbar("component", "Component toolbar", "Alt+B", "component"),
  part("panels", "Panel selector", "top"),
  {
    ...part("help", "Help and updates", "top", "getting-help"),
    regions: ["help", "settings", "code"],
    hotspots: { settings: "Settings", code: "Connect from code" },
  },
];

/**
 * Returns the step with the given key.
 * @throws {Error} if no step has the key.
 */
export const find = (key: string): Step => {
  const step = STEPS.find((s) => s.key === key);
  if (step == null) throw new Error(`unknown tour step: ${key}`);
  return step;
};
