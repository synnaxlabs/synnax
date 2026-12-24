// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Form } from "@/schematic/node/common/form";
import type { FormProps } from "@/schematic/node/spec";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";
import { Value } from "@/vis/value";

/** The name of the symbol. */
export const NAME = "Readout";

const path = deep.path<schematic.ReadoutNodeConfig>();

interface ContentProps {
  /** Set when the channel holds text. */
  text: boolean;
  /** Set when the readout has an enumeration. */
  named: boolean;
}

const useContent = (): ContentProps => {
  const channel = Base.useFieldValue(path.channel);
  const { data: dataType } = Channel.useResultDataType(
    primitive.isZero(channel) ? null : { key: channel },
  );
  return {
    text: dataType?.isVariable === true,
    named: Base.useFieldValue(path.enumeration, { optional: true }) != null,
  };
};

const TelemForm = ({ text, named }: ContentProps): ReactElement => {
  const { value, onChange } = Base.useField(path.channel);
  return (
    <Base.Sections x>
      <Base.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            allowNone
            value={value}
            query={Value.CHANNEL_QUERY}
            onChange={(key: channel.Key | null) => onChange(key ?? 0)}
          />
        </Input.Item>
        {(named || !text) && (
          <Form.EnumerationField path={path.enumeration} symbolName={NAME} />
        )}
        {!named && !text && <Value.AveragingField />}
      </Base.Section>
      {!named && !text && <Value.FormatSection />}
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

// The width is automatic until a person types one or drags the side of the readout.
const WidthField = (): ReactElement => (
  <Base.Field path={path.inlineSize} label="Width" padHelpText={false}>
    {({ value, onChange }) => {
      const auto = value == null;
      const clear = (): void => onChange(undefined);
      return (
        <Input.Numeric
          {...Form.VALUE_WIDTH_INPUT_PROPS}
          value={value}
          onChange={onChange}
          onClear={clear}
          // A drag with no width to start from would start at zero.
          showDragHandle={!auto}
          endContent={
            auto ? <Input.AutoBadge /> : Form.VALUE_WIDTH_INPUT_PROPS.endContent
          }
        >
          {!auto && <Input.AutoButton onClick={clear} />}
        </Input.Numeric>
      );
    }}
  </Base.Field>
);

export const ReadoutForm = ({ places, tab, onTabChange }: FormProps): ReactElement => {
  const content = useContent();
  const tabs: Properties.TabKey[] = ["telemetry", "style", "label"];
  // Redlines color a number by its size, which text and the name of an entry have not.
  if (!content.text && !content.named) tabs.push("redline");
  return (
    <Properties.Tabs tabs={tabs} tab={tab} onTabChange={onTabChange}>
      <Tabs.Content itemKey="style">
        <Base.Sections x>
          <Base.Section title="Appearance">
            <Form.ColorField path={path.strokeColor} label="Stroke" />
            <Form.FillField />
            <Form.ColorField path={path.textColor} label="Text" />
            <Form.LevelSizeField />
            <WidthField />
          </Base.Section>
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Form.LabelSections places={places} />
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <TelemForm {...content} />
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Value.RedlineForm path={path.redline} markable />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
