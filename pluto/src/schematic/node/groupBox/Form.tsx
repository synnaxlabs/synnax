// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/groupBox/Form.css";

import { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/css";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import {
  BORDER_RADIUS,
  paddingOf,
  type Side,
  SPACING_BOUNDS,
  withSides,
} from "@/schematic/node/groupBox/config";
import { WallFields } from "@/schematic/node/groupBox/WallFields";
import type { FormProps } from "@/schematic/node/spec";
import { Properties } from "@/vis/properties";

const path = deep.path<schematic.GroupBoxNodeConfig>();

const COLUMN_BOUNDS = { lower: 1, upper: 20 };

const SPACING_DRAG_SCALE = { x: 0.25, y: 2 };

/** FREE is the key of the layout option that places no parts, which reads as an absent
 * layout. */
const FREE = "free";

type LayoutKey = schematic.GroupLayout["type"] | typeof FREE;

const LAYOUTS: Record<LayoutKey, string> = {
  free: "Free",
  row: "Row",
  column: "Column",
  grid: "Grid",
};

const LINE_ALIGNS: Record<schematic.SideAlign, string> = {
  start: "Top",
  center: "Middle",
  end: "Bottom",
};

const COLUMN_ALIGNS: Record<schematic.SideAlign, string> = {
  start: "Left",
  center: "Center",
  end: "Right",
};

interface PaddingEntry {
  sides: readonly Side[];
  label: string;
  icon: ReactElement;
}

const PAIRS: PaddingEntry[] = [
  {
    sides: ["top", "bottom"],
    label: "Top and bottom padding",
    icon: <Icon.Padding.Vertical />,
  },
  {
    sides: ["left", "right"],
    label: "Left and right padding",
    icon: <Icon.Padding.Horizontal />,
  },
];

const EACH: PaddingEntry[] = [
  { sides: ["top"], label: "Top padding", icon: <Icon.Border.Top /> },
  { sides: ["right"], label: "Right padding", icon: <Icon.Border.Right /> },
  { sides: ["bottom"], label: "Bottom padding", icon: <Icon.Border.Bottom /> },
  { sides: ["left"], label: "Left padding", icon: <Icon.Border.Left /> },
];

/** PaddingField edits the padding in pairs of sides, or each side by itself. */
const PaddingField = (): ReactElement => {
  const { set } = Base.useContext();
  const padding = paddingOf({
    padding: Base.useFieldValue(path.padding, { optional: true }) ?? undefined,
    fillColor: Base.useFieldValue(path.fillColor, { optional: true }) ?? undefined,
    strokeColor: Base.useFieldValue(path.strokeColor, { optional: true }) ?? undefined,
  });
  const [each, setEach] = useState(
    padding.top !== padding.bottom || padding.left !== padding.right,
  );
  return (
    <Input.Item label="Padding" align="start" padHelpText={false}>
      <Flex.Box x align="center" gap="small">
        {(each ? EACH : PAIRS).map(({ sides, label, icon }) => (
          <Input.Numeric
            key={label}
            className={CSS.BE("group-box-form", "padding")}
            aria-label={label}
            value={
              sides.every((s) => padding[s] === padding[sides[0]])
                ? padding[sides[0]]
                : undefined
            }
            placeholder="Mixed"
            onChange={(value) => set(path.padding, withSides(padding, sides, value))}
            bounds={SPACING_BOUNDS}
            integer
            showDragHandle={false}
            startContent={icon}
          />
        ))}
        <Button.Toggle
          value={each}
          onChange={setEach}
          tooltip={each ? "Set sides in pairs" : "Set each side"}
          aria-label="Set each side"
        >
          <Icon.Padding.Each />
        </Button.Toggle>
      </Flex.Box>
    </Input.Item>
  );
};

/** LayoutSection edits how a group places its parts, and the room around them. */
const LayoutSection = ({ partCount }: Pick<FormProps, "partCount">): ReactElement => {
  const { set } = Base.useContext();
  const layout = Base.useFieldValue(path.layout, { optional: true });
  const change = (fields: Partial<Omit<schematic.GridGroupLayout, "type">>): void => {
    if (layout != null) set(path.layout, { ...layout, ...fields });
  };
  const handleTypeChange = (type: LayoutKey): void => {
    if (type === FREE) return set(path.layout, undefined);
    // A new grid is about as wide as it is tall.
    const columns = partCount == null ? undefined : Math.ceil(Math.sqrt(partCount));
    set(path.layout, schematic.groupLayoutZ.parse({ columns, ...layout, type }));
  };
  const aligns = layout?.type === "column" ? COLUMN_ALIGNS : LINE_ALIGNS;
  return (
    <Base.Section title="Group layout">
      <Input.Item label="Layout" align="start" padHelpText={false}>
        <Select.Buttons value={layout?.type ?? FREE} onChange={handleTypeChange}>
          {Object.entries(LAYOUTS).map(([key, name]) => (
            <Select.Item key={key} itemKey={key}>
              {name}
            </Select.Item>
          ))}
        </Select.Buttons>
      </Input.Item>
      {layout != null && (
        <Input.Item label="Gap" align="start" padHelpText={false}>
          <Input.Numeric
            value={layout.gap}
            onChange={(gap) => change({ gap })}
            bounds={SPACING_BOUNDS}
            dragScale={SPACING_DRAG_SCALE}
            integer
            endContent="px"
          />
        </Input.Item>
      )}
      {layout?.type === "grid" && (
        <Input.Item label="Columns" align="start" padHelpText={false}>
          <Input.Numeric
            value={layout.columns}
            onChange={(columns) => change({ columns })}
            bounds={COLUMN_BOUNDS}
            integer
          />
        </Input.Item>
      )}
      {layout != null && (
        <Input.Item label="Align" align="start" padHelpText={false}>
          <Select.Buttons
            value={layout.align}
            onChange={(align: schematic.SideAlign) => change({ align })}
          >
            {Object.entries(aligns).map(([key, name]) => (
              <Select.Item key={key} itemKey={key}>
                {name}
              </Select.Item>
            ))}
          </Select.Buttons>
        </Input.Item>
      )}
      <PaddingField />
    </Base.Section>
  );
};

const AppearanceSection = (): ReactElement => (
  <Base.Section title="Appearance">
    <Form.FillField />
    <Form.ColorField
      path={path.strokeColor}
      label="Border"
      fallback={Form.noFillFallback}
    />
    <Base.Field path={path.borderRadius} label="Border radius" padHelpText={false}>
      {({ value, onChange }) => (
        <Input.Numeric
          value={value ?? BORDER_RADIUS}
          onChange={onChange}
          bounds={SPACING_BOUNDS}
          dragScale={SPACING_DRAG_SCALE}
          integer
          endContent="px"
        />
      )}
    </Base.Field>
  </Base.Section>
);

/**
 * GroupBoxForm edits what a group has of its own: how it places its parts, its look,
 * and its label. A lock hides what would move the parts. A container and an assembly
 * edit their name, and a container its wall.
 */
export const GroupBoxForm = ({
  arrange,
  partCount,
  pinned = false,
  tab,
  onTabChange,
}: FormProps): ReactElement => {
  const { set } = Base.useContext();
  const wall = Base.useFieldValue(path.wall, { optional: true });
  const assembly = Base.useFieldValue(path.assembly, { optional: true }) === true;
  const layout = Base.useFieldValue(path.layout, { optional: true });
  if (wall != null || assembly)
    return (
      <Base.Sections x>
        <Base.Section title={wall == null ? "Group" : "Container"}>
          <Label.NameField />
          {wall != null && (
            <WallFields value={wall} onChange={(next) => set(path.wall, next)} />
          )}
        </Base.Section>
      </Base.Sections>
    );
  return (
    <Properties.Tabs
      tabs={pinned ? ["style", "label"] : ["arrange", "style", "label"]}
      tab={tab}
      onTabChange={onTabChange}
    >
      <Tabs.Content itemKey="arrange">
        <Base.Sections x>
          <LayoutSection partCount={partCount} />
          {layout == null && arrange}
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="style">
        <Base.Sections x>
          <AppearanceSection />
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Form.LabelSections />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
