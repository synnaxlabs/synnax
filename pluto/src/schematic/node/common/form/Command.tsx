// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { FillField, primaryFallback } from "@/schematic/node/common/form/Color";
import { ControlIconField } from "@/schematic/node/common/form/Control";
import { VALUE_WIDTH_INPUT_PROPS } from "@/schematic/node/common/form/input";
import { LabelSections } from "@/schematic/node/common/form/Label";
import { SizeField } from "@/schematic/node/common/form/Size";
import type { FormProps } from "@/schematic/node/spec";
import { Command as BaseCommand } from "@/vis/command";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const path = deep.path<{ inlineSize: number }>();

export interface CommandProps extends FormProps {
  /** stateSection is the section that picks the state the symbol shows. */
  stateSection: ReactElement;
  /** commandFields holds fields to show after the command channel. */
  commandFields?: ReactNode;
  /** appearance holds fields to show after the shared appearance fields. */
  appearance?: ReactNode;
}

const CommandTelemForm = ({
  stateSection,
  commandFields,
}: Pick<CommandProps, "stateSection" | "commandFields">): ReactElement => (
  <Form.Sections x>
    {stateSection}
    <Form.Section title="Command">
      <BaseCommand.ChannelField />
      {commandFields}
      <BaseCommand.DelayField />
      <ControlIconField />
    </Form.Section>
    <Form.Section title="Staleness">
      <Staleness.TimeoutField />
    </Form.Section>
  </Form.Sections>
);

/** The form of a symbol that shows a state and writes a value to a command channel. */
export const Command = ({
  tab,
  onTabChange,
  stateSection,
  commandFields,
  appearance,
  places,
}: CommandProps): ReactElement => (
  <Properties.Tabs
    tabs={["control", "style", "label"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <Form.Sections x>
        <Form.Section title="Appearance">
          <FillField fallback={primaryFallback} />
          <SizeField />
          <Form.NumericField
            path={path.inlineSize}
            label="Width"
            padHelpText={false}
            inputProps={VALUE_WIDTH_INPUT_PROPS}
          />
          {appearance}
        </Form.Section>
      </Form.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <LabelSections places={places} />
    </Tabs.Content>
    <Tabs.Content itemKey="control">
      <CommandTelemForm stateSection={stateSection} commandFields={commandFields} />
    </Tabs.Content>
  </Properties.Tabs>
);
