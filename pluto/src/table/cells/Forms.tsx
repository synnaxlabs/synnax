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
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, type CrudeTimeSpan, deep, notation, TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { LinePlot } from "@/lineplot";
import { Notation } from "@/notation";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";
import { Value } from "@/vis/value";

const path = deep.path<table.ValueCellConfig>();
const textPath = deep.path<table.TextCellConfig>();

/** The colors a cell paints while one of its colors is absent. */
export const colorFallbacks = {
  textColor: (theme: Theming.Theme): color.Color => theme.colors.gray.l11,
  fillColor: (): color.Color => color.TRANSPARENT,
};

/** Props for a cell variant's form. */
export interface FormProps extends Properties.SelectionProps {}

const TelemForm = () => {
  const theme = Theming.use();
  const { value, onChange } = Form.useField(path);
  return (
    <>
      <Form.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            allowNone
            value={value.channel}
            query={Value.CHANNEL_QUERY}
            onChange={(key: channel.Key | null) =>
              onChange({ ...value, channel: key ?? 0 })
            }
          />
        </Input.Item>
        <Input.Item label="Averaging window" padHelpText={false}>
          <Input.Numeric
            value={value.rollingAverage}
            bounds={{ lower: 1, upper: 100 }}
            integer
            onChange={(rollingAverage) => onChange({ ...value, rollingAverage })}
          />
        </Input.Item>
      </Form.Section>
      <Form.Section title="Format">
        <Input.Item label="Notation" padHelpText={false}>
          <Notation.Select
            value={value.notation}
            onChange={(next: notation.Notation) =>
              onChange({ ...value, notation: next })
            }
          />
        </Input.Item>
        <Input.Item label="Precision" padHelpText={false}>
          <Input.Numeric
            value={value.precision ?? 2}
            onChange={(precision) => onChange({ ...value, precision })}
            integer
            bounds={notation.PRECISION_BOUNDS}
          />
        </Input.Item>
      </Form.Section>
      <Form.Section title="Staleness">
        <Color.Field
          path={path.stalenessColor}
          fallback={Staleness.resolveColor(undefined, theme)}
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
          <Value.LocationField path={path.sparkline.valueLocation} />
        </Form.Section>
      )}
    </>
  );
};

const NUMERIC_QUERY: Channel.ListQuery = {
  where: { not: { dataType: { in: LinePlot.UNPLOTTABLE_DATA_TYPES } } },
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
          query={NUMERIC_QUERY}
        />
      )}
    </Form.Field>
  );
};

export const ValueForm = ({ tab, onTabChange }: FormProps) => {
  const theme = Theming.use();
  const resolve = Color.useResolve();
  const fill = Form.useFieldValue(path.fillColor, { optional: true });
  return (
    <Properties.Tabs
      tabs={["telemetry", "style", "redline"]}
      tab={tab}
      onTabChange={onTabChange}
    >
      <Tabs.Content itemKey="style">
        <Form.Sections x>
          <Form.Section title="Appearance">
            <Color.Field
              path={path.textColor}
              label="Text"
              fallback={colorFallbacks.textColor(theme)}
            />
            <Color.Field
              path={path.fillColor}
              label="Fill"
              fallback={colorFallbacks.fillColor()}
            />
            <Form.Field path={path.level} label="Size" padHelpText={false}>
              {(p) => <Select.Text.Level {...p} />}
            </Form.Field>
          </Form.Section>
          <SparklineForm />
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Form.Sections x>
          <TelemForm />
        </Form.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Value.RedlineForm
          path={path.redline}
          background={resolve(fill ?? undefined)}
        />
      </Tabs.Content>
    </Properties.Tabs>
  );
};

export const TextForm = (): ReactElement => {
  const theme = Theming.use();
  return (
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
          fallback={colorFallbacks.textColor(theme)}
        />
        <Color.Field
          path={textPath.fillColor}
          label="Fill"
          fallback={colorFallbacks.fillColor()}
        />
      </Form.Section>
    </Form.Sections>
  );
};
