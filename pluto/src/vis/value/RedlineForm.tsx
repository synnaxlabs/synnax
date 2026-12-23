// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/value/RedlineForm.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Color as Base } from "@synnaxlabs/lyra/color";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, type compare, deep, id } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement, ReactNode } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { bandStrip } from "@/vis/bandStrip/aether";

const root = deep.path<{ units?: string }>();

const ascending: compare.Comparator<color.Band> = (a, b) => a.threshold - b.threshold;

interface BarProps {
  /** The CSS background the canvas paints for the band. */
  on: string;
  /** The CSS background during the off half of a flash, for a flashing band. */
  off?: string;
}

// One segment of the color bar down the left edge of the list. Adjacent segments join
// into one bar that paints what the canvas paints.
const Bar = ({ on, off }: BarProps): ReactElement => (
  <div
    className={CSS.cls(CSS.BE("redline-form", "bar"), off != null && CSS.M("flashing"))}
    style={{ "--pluto-redline-on": on, "--pluto-redline-off": off } as CSSProperties}
  />
);

interface BandItemProps {
  itemKey: string;
  index: number;
  path: deep.Path<color.Band[]>;
  bar: BarProps;
  duplicate: boolean;
  /** Whether a person can mark the band as normal. */
  markable: boolean;
  onRemove: (key: string) => void;
}

const BandItem = ({
  itemKey,
  index,
  path,
  bar,
  duplicate,
  markable,
  onRemove,
}: BandItemProps): ReactElement => {
  const bandPath = path[itemKey];
  return (
    <List.Item itemKey={itemKey} index={index} x align="center" gap="small">
      <Bar {...bar} />
      <Form.Field path={bandPath.color} showLabel={false} showHelpText={false}>
        {({ value, onChange }) => (
          <Base.Swatch value={value} onChange={onChange} size="small" bordered />
        )}
      </Form.Field>
      <Text.Text level="small" color={9} className={CSS.BE("redline-form", "relation")}>
        ≥
      </Text.Text>
      <Form.NumericField
        path={bandPath.threshold}
        showLabel={false}
        showHelpText={false}
        grow
        inputProps={{
          size: "small",
          showDragHandle: false,
          status: duplicate ? "error" : undefined,
          tooltip: duplicate ? "Duplicate threshold" : undefined,
        }}
      />
      <Flex.Box x gap="small" className={CSS.BE("redline-form", "actions")}>
        {markable && (
          <Form.Field path={bandPath.normal} showLabel={false} showHelpText={false}>
            {({ value, onChange }) => (
              <Button.Toggle
                value={value}
                onChange={onChange}
                size="small"
                tooltip="Values in this band are normal"
                aria-label="Normal"
              >
                <Icon.Check />
              </Button.Toggle>
            )}
          </Form.Field>
        )}
        <Form.Field path={bandPath.flashing} showLabel={false} showHelpText={false}>
          {({ value, onChange }) => (
            <Button.Toggle
              value={value}
              onChange={onChange}
              size="small"
              tooltip="Flash while the value is in this band"
            >
              <Icon.Bolt />
            </Button.Toggle>
          )}
        </Form.Field>
        <Button.Button
          onClick={() => onRemove(itemKey)}
          size="small"
          variant="text"
          aria-label="Remove band"
          reveal
        >
          <Icon.Close />
        </Button.Button>
      </Flex.Box>
    </List.Item>
  );
};

interface FloorItemProps {
  background?: color.Color;
  /** Whether the background differs across the values that the form edits. */
  backgroundMixed: boolean;
  /** The lowest band threshold, or undefined when there are no bands. */
  threshold?: number;
  units: string;
}

// Values below every threshold show the value's background, set in the style tab. The
// item mirrors a band's columns so the two line up.
const FloorItem = ({
  background,
  backgroundMixed,
  threshold,
  units,
}: FloorItemProps): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("redline-form", "floor")}>
    <Bar on={color.cssString(background ?? color.TRANSPARENT)} />
    <Base.Swatch
      value={background ?? color.TRANSPARENT}
      size="small"
      bordered
      tooltip="Set the background in the style tab"
    />
    {threshold != null && (
      <Text.Text level="small" color={9} className={CSS.BE("redline-form", "relation")}>
        &lt;
      </Text.Text>
    )}
    <Text.Text
      level="small"
      grow
      square={false}
      className={CSS.BE("redline-form", "floor-value")}
    >
      {threshold == null ? "All values" : `${threshold} ${units}`.trimEnd()}
    </Text.Text>
    <Flex.Box x className={CSS.BE("redline-form", "actions")}>
      <Text.Text level="small" color={9}>
        {backgroundMixed ? "Mixed" : background == null ? "No fill" : "Fill"}
      </Text.Text>
    </Flex.Box>
  </Flex.Box>
);

interface TransitionFieldProps {
  path: deep.Path<color.Scale>;
  /** Whether the transition differs across the values, so no option is selected. */
  mixed: boolean;
}

const TransitionField = ({ path, mixed }: TransitionFieldProps): ReactElement => (
  <Form.Field path={path.smooth} label="Transition" padHelpText={false}>
    {({ value, onChange }) => (
      <Select.Buttons
        value={mixed ? undefined : value ? "smooth" : "steps"}
        onChange={(v: string) => onChange(v === "smooth")}
      >
        <Select.Item itemKey="steps">Steps</Select.Item>
        <Select.Item itemKey="smooth">Smooth</Select.Item>
      </Select.Buttons>
    )}
  </Form.Field>
);

export interface RedlineSectionsProps {
  /** The path of the redline. */
  path: deep.Path<color.Scale>;
  /** The fill behind the value where no band paints. Absent paints no fill. */
  background?: color.Color;
  /**
   * Set when a strip shows the bands. A strip paints no fill below them, and its bands
   * can be normal.
   */
  strip?: boolean;
  /** Whether the fill differs across the values that the form edits. */
  backgroundMixed?: boolean;
  /** Whether the transition differs across the values that the form edits. */
  smoothMixed?: boolean;
  /** The titles of the band and option sections. */
  titles?: { bands: string; options: string };
  /** Shown in the header of the band section. */
  actions?: ReactNode;
}

const DEFAULT_TITLES = { bands: "Bands", options: "Options" };

/**
 * Edits a redline as a list of threshold bands, lowest first, in two sections to place
 * inside a `Form.Sections`. Rows sort by threshold as thresholds change. Reads the
 * value's units from the form root.
 */
export const RedlineSections = ({
  path,
  background,
  strip = false,
  backgroundMixed = false,
  smoothMixed = false,
  titles = DEFAULT_TITLES,
  actions,
}: RedlineSectionsProps): ReactElement => {
  const redline = Form.useFieldValue(path);
  const units = Form.useFieldValue(root.units, { optional: true }) ?? "";
  const { push, remove } = Form.useFieldListUtils(path.bands);
  const theme = Theming.use();
  const seriesColors = Color.useSeriesValues();
  const { bands, smooth } = redline;
  const sorted = bands.toSorted(ascending);
  const keys = sorted.map(({ key }) => key);
  const fill = color.cssString(background ?? color.TRANSPARENT);
  const items = new Map(
    sorted.map(({ key, threshold, color: c, flashing }, i) => {
      const css = color.cssString(c);
      const next = sorted.at(i + 1);
      const on =
        smooth && next != null
          ? `linear-gradient(to bottom, ${css}, ${color.cssString(next.color)})`
          : css;
      const off = strip
        ? color.cssString(
            color.setOpacity(c, color.opacity(c) * bandStrip.FLASH_OPACITY),
          )
        : fill;
      const bar: BarProps = { on, off: flashing ? off : undefined };
      const duplicate = sorted.some((b, j) => j !== i && b.threshold === threshold);
      return [key, { bar, duplicate }];
    }),
  );
  const lowest = sorted.at(0);

  const handleAdd = (): void => {
    const [highest, second] = sorted.toReversed();
    let threshold = 0;
    if (highest != null) {
      const step = second == null ? 0 : highest.threshold - second.threshold;
      threshold = highest.threshold + (step > 0 ? step : 1);
    }
    const palette = [theme.colors.warning.z, theme.colors.error.z, ...seriesColors];
    push(
      {
        key: id.create(),
        threshold,
        color: color.construct(palette[bands.length % palette.length]),
        flashing: false,
        normal: false,
      },
      ascending,
    );
  };

  return (
    <>
      <Form.Section
        title={titles.bands}
        actions={actions}
        className={CSS.B("redline-form")}
      >
        <Flex.Box y empty className={CSS.BE("redline-form", "bands")}>
          {!strip && (
            <FloorItem
              background={background}
              backgroundMixed={backgroundMixed}
              threshold={lowest?.threshold}
              units={units}
            />
          )}
          <List.Frame data={keys}>
            <List.Scroll>
              <List.Items<string>>
                {({ itemKey, index }) => {
                  const item = items.get(itemKey);
                  if (item == null) return null;
                  return (
                    <BandItem
                      key={itemKey}
                      itemKey={itemKey}
                      index={index}
                      path={path.bands}
                      markable={strip}
                      onRemove={remove}
                      {...item}
                    />
                  );
                }}
              </List.Items>
            </List.Scroll>
          </List.Frame>
          <Button.Button
            onClick={handleAdd}
            variant="text"
            size="small"
            textColor={10}
            className={CSS.BE("redline-form", "add")}
          >
            <Icon.Add />
            Add band
          </Button.Button>
        </Flex.Box>
      </Form.Section>
      <Form.Section title={titles.options}>
        <TransitionField path={path} mixed={smoothMixed} />
      </Form.Section>
    </>
  );
};

export interface RedlineFormProps extends Pick<
  RedlineSectionsProps,
  "path" | "background" | "strip"
> {}

/** Edits a redline in its own `Form.Sections`. See {@link RedlineSections}. */
export const RedlineForm = (props: RedlineFormProps): ReactElement => (
  <Form.Sections x>
    <RedlineSections {...props} />
  </Form.Sections>
);
