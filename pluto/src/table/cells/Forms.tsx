// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, table } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  type color,
  type CrudeTimeSpan,
  deep,
  location,
  TimeSpan,
} from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Properties } from "@/vis/properties";
import { Readout } from "@/vis/readout";
import { Staleness } from "@/vis/staleness";
import { Value } from "@/vis/value";

const path = deep.path<table.ReadoutCellConfig>();
const textPath = deep.path<table.TextCellConfig>();

/** The colors that a cell paints while one of its colors is absent. */
export const colorFallbacks = {
  textColor: (t: Theming.Theme, fill?: color.Color): color.Color =>
    theme.textOn(t, t.colors.gray.l11, fill),
  controlColor: (t: Theming.Theme): color.Color => t.colors.primary.z,
};

/** Props for a cell variant's form. */
export interface FormProps extends Properties.SelectionProps {
  /** The fill behind the content, which the color of automatic text suits. */
  fill?: color.Color;
  /** Edits the fill, which the cell holds, not its config. */
  fillField?: ReactNode;
  /** Edits the borders, which the cell holds, not its config. */
  bordersSection?: ReactNode;
  /** Edits the size of the row and the column that hold the cell. */
  sizeSection?: ReactNode;
}

/** The tab with what a cell shares with its row and its column. */
export const ArrangeContent = ({ children }: PropsWithChildren): ReactElement => (
  <Tabs.Content itemKey="arrange">
    <Form.Sections x>{children}</Form.Sections>
  </Tabs.Content>
);

const TelemForm = () => {
  const t = Theming.use();
  return (
    <>
      <Readout.SourceSections draftName="Readout" />
      <Form.Section title="Staleness">
        <Color.Field
          path={path.stalenessColor}
          fallback={Staleness.resolveColor(undefined, t)}
        />
        <Staleness.TimeoutField />
      </Form.Section>
    </>
  );
};

const MIN_TIME_SPAN = TimeSpan.seconds(1);
const MAX_TIME_SPAN = TimeSpan.hours(1);

const checkTimeSpan = (crude: CrudeTimeSpan): string | null => {
  const span = new TimeSpan(crude);
  if (span.lessThan(MIN_TIME_SPAN)) return "Time span must be 1s or more";
  if (span.greaterThan(MAX_TIME_SPAN)) return "Time span must be 1h or less";
  return null;
};

const SparklineForm = () => {
  const visible = Form.useFieldValue(path.sparkline.visible);
  return (
    <>
      <Form.Section title="Sparkline">
        <Form.SwitchField
          path={path.sparkline.visible}
          label="Visible"
          padHelpText={false}
        />
        <Form.Field<table.SparklineStyle>
          path={path.sparkline.style}
          label="Style"
          padHelpText={false}
          visible={visible}
        >
          {({ value, onChange }) => (
            <Select.Buttons value={value} onChange={onChange}>
              <Select.Item itemKey="line">Line</Select.Item>
              <Select.Item itemKey="area">Line and fill</Select.Item>
            </Select.Buttons>
          )}
        </Form.Field>
        <Form.SwitchField
          path={path.sparkline.overlaid}
          label="Overlay"
          padHelpText={false}
          visible={visible}
        />
        <Form.SwitchField
          path={path.sparkline.redlineVisible}
          label="Redline"
          padHelpText={false}
          visible={visible}
        />
        <Form.Field<number>
          path={path.sparkline.timeSpan}
          label="Time span"
          padHelpText={false}
          visible={visible}
        >
          {(p) => <Input.TimeSpan {...p} inline check={checkTimeSpan} />}
        </Form.Field>
        <SparklineChannelsField visible={visible} />
      </Form.Section>
      {visible && (
        <Form.Section title="Value">
          <Value.LocationField path={path.location} fallback={location.CENTER_LEFT} />
        </Form.Section>
      )}
    </>
  );
};

const SparklineChannelsField = ({ visible }: { visible: boolean }) => {
  const { length } = Form.useFieldValue(path.sparkline.channels);
  const full = length >= Value.MAX_SPARKLINE_CHANNELS;
  return (
    <Form.Field<channel.Key[]>
      path={path.sparkline.channels}
      label="Extra channels"
      padHelpText={false}
      visible={visible}
      helpText={full ? "A sparkline draws up to four extra channels" : undefined}
    >
      {({ value, onChange }) => (
        <Channel.SelectMultiple
          value={value}
          onChange={(keys: channel.Key[]) =>
            onChange(keys.slice(0, Value.MAX_SPARKLINE_CHANNELS))
          }
          query={Value.SPARKLINE_CHANNEL_QUERY}
        />
      )}
    </Form.Field>
  );
};

export const ReadoutForm = ({
  tab,
  onTabChange,
  fill,
  fillField,
  bordersSection,
  sizeSection,
}: FormProps) => {
  const t = Theming.use();
  // Text and the name of an entry have no size, which a redline and a sparkline draw.
  const isNumber = Readout.useFormKind() === "number";
  const tabs: Properties.TabKey[] = ["telemetry", "style"];
  if (isNumber) tabs.push("redline");
  tabs.push("arrange");
  return (
    <Properties.Tabs tabs={tabs} tab={tab} onTabChange={onTabChange}>
      <Tabs.Content itemKey="style">
        <Form.Sections x>
          <Form.Section title="Appearance">
            <Color.Field
              path={path.textColor}
              label="Text"
              fallback={colorFallbacks.textColor(t, fill)}
            />
            {fillField}
            <Form.Field path={path.level} label="Size" padHelpText={false}>
              {(p) => <Select.Text.Level {...p} />}
            </Form.Field>
          </Form.Section>
          {bordersSection}
          {isNumber && <SparklineForm />}
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Form.Sections x>
          <TelemForm />
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Value.RedlineForm path={path.redline} />
      </Tabs.Content>
      <ArrangeContent>{sizeSection}</ArrangeContent>
    </Properties.Tabs>
  );
};

const TEXT_TABS: Properties.TabKey[] = ["style", "arrange"];

export const TextForm = ({
  tab,
  onTabChange,
  fill,
  fillField,
  bordersSection,
  sizeSection,
}: FormProps): ReactElement => {
  const t = Theming.use();
  return (
    <Properties.Tabs tabs={TEXT_TABS} tab={tab} onTabChange={onTabChange}>
      <Tabs.Content itemKey="style">
        <Form.Sections x>
          <Form.Section title="Text">
            <Form.TextField path={textPath.value} label="Text" padHelpText={false} />
            <Form.Field path={textPath.level} label="Size" padHelpText={false}>
              {(p) => <Select.Text.Level {...p} />}
            </Form.Field>
            <Form.Field path={textPath.weight} label="Weight" padHelpText={false}>
              {(p) => <Select.Text.Weight {...p} />}
            </Form.Field>
            <Form.Field path={textPath.align} label="Alignment" padHelpText={false}>
              {(p) => <Select.Flex.Alignment {...p} />}
            </Form.Field>
          </Form.Section>
          <Form.Section title="Appearance">
            <Color.Field
              path={textPath.textColor}
              label="Text"
              fallback={colorFallbacks.textColor(t, fill)}
            />
            {fillField}
          </Form.Section>
          {bordersSection}
        </Form.Sections>
      </Tabs.Content>
      <ArrangeContent>{sizeSection}</ArrangeContent>
    </Properties.Tabs>
  );
};
