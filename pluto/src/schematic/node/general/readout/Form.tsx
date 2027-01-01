// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import type { ColorFallbacks, FormProps } from "@/schematic/node/spec";
import { Text } from "@/text";
import { Properties } from "@/vis/properties";
import { Readout } from "@/vis/readout";
import { Staleness } from "@/vis/staleness";
import { Value } from "@/vis/value";

/** The name of the symbol. */
export const NAME = "Readout";

const path = deep.path<schematic.ReadoutNodeConfig>();

export const colorFallbacks = {
  // The quiet border of the box.
  strokeColor: (t) => t.colors.gray.l6,
} satisfies ColorFallbacks;

const TelemForm = (): ReactElement => {
  const draftName = Label.useDraftName(NAME);
  return (
    <Base.Sections x>
      <Readout.SourceSections draftName={draftName} />
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

const TextFields = (): ReactElement => {
  const t = Theming.use();
  const fillColor = Base.useFieldValue(path.fillColor, { optional: true }) ?? undefined;
  const [fill] = Color.useValues([fillColor]);
  return (
    <Text.FormFields path={path} fallback={theme.textOn(t, t.colors.gray.l11, fill)} />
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
  const tabs: Properties.TabKey[] = ["telemetry", "style", "label"];
  // Redlines color a number by its size, which text and the name of an entry have not.
  if (Readout.useFormKind() === "number") tabs.push("redline");
  return (
    <Properties.Tabs tabs={tabs} tab={tab} onTabChange={onTabChange}>
      <Tabs.Content itemKey="style">
        <Base.Sections x>
          <Base.Section title="Text">
            <TextFields />
          </Base.Section>
          <Base.Section title="Appearance">
            <Form.ColorField
              path={path.strokeColor}
              label="Stroke"
              fallback={colorFallbacks.strokeColor}
            />
            <Form.FillField />
            <WidthField />
          </Base.Section>
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Form.LabelSections places={places} />
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <TelemForm />
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Value.RedlineForm path={path.redline} />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
