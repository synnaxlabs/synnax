// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { withCommand } from "@/schematic/node/command";
import { ActivationDelayField } from "@/schematic/node/common/form/ActivationDelay";
import { FillField, primaryFallback } from "@/schematic/node/common/form/Color";
import { ControlIconField } from "@/schematic/node/common/form/Control";
import { VALUE_WIDTH_INPUT_PROPS } from "@/schematic/node/common/form/input";
import { LabelSections } from "@/schematic/node/common/form/Label";
import { SizeField } from "@/schematic/node/common/form/Size";
import type { FormProps } from "@/schematic/node/spec";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const path = deep.path<{ commandChannel: channel.Key; inlineSize: number }>();

export interface CommandProps extends FormProps {
  /** stateSection is the section that picks the state the symbol shows. */
  stateSection: ReactElement;
  /** appearance holds fields to show after the shared appearance fields. */
  appearance?: ReactNode;
}

const CommandTelemForm = ({ stateSection }: Pick<CommandProps, "stateSection">) => {
  const { value, onChange } = Base.useField(path);
  const handleSinkChange = (v: channel.Key | null): void =>
    onChange(withCommand(value, v ?? 0));
  return (
    <Base.Sections x>
      {stateSection}
      <Base.Section title="Command">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            allowNone
            value={value.commandChannel}
            onChange={handleSinkChange}
          />
        </Input.Item>
        <ActivationDelayField />
        <ControlIconField />
      </Base.Section>
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

/** The form of a symbol that shows a state and writes a value to a command channel. */
export const Command = ({
  tab,
  onTabChange,
  stateSection,
  appearance,
  places,
}: CommandProps): ReactElement => (
  <Properties.Tabs
    tabs={["control", "style", "label"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <Base.Sections x>
        <Base.Section title="Appearance">
          <FillField fallback={primaryFallback} />
          <SizeField />
          <Base.NumericField
            path={path.inlineSize}
            label="Width"
            padHelpText={false}
            inputProps={VALUE_WIDTH_INPUT_PROPS}
          />
          {appearance}
        </Base.Section>
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <LabelSections places={places} />
    </Tabs.Content>
    <Tabs.Content itemKey="control">
      <CommandTelemForm stateSection={stateSection} />
    </Tabs.Content>
  </Properties.Tabs>
);
