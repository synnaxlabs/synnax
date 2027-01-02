// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import type { ColorFallbacks, FormProps } from "@/schematic/node/spec";
import { Button } from "@/vis/button";
import { Command } from "@/vis/command";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const path = deep.path<schematic.ButtonNodeConfig>();

/** The name of the symbol. */
export const NAME = "Button";

export const colorFallbacks = {
  fillColor: Form.primaryFallback,
} satisfies ColorFallbacks;

const ButtonTelemForm = (): ReactElement => {
  const mode = Base.useFieldValue(path.mode);
  return (
    <Base.Sections x>
      <Command.StateSection>
        <Form.EnumerationField path={path.enumeration} symbolName={NAME} />
      </Command.StateSection>
      <Base.Section title="Command">
        <Command.ChannelField />
        <Form.ControlIconField />
      </Base.Section>
      <Base.Section title="Actuation">
        <Base.Field path={path.mode} label="Mode">
          {({ value, onChange }) => (
            <Button.SelectMode value={value} onChange={onChange} />
          )}
        </Base.Field>
        {/* The delay and the confirm gate single-shot actuation (fire, pulse).
            Momentary's hold is the actuation, so the fields are hidden there. */}
        {mode !== "momentary" && (
          <>
            <Command.DelayField />
            <Command.ConfirmField />
          </>
        )}
      </Base.Section>
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

export const ButtonForm = ({ places, tab, onTabChange }: FormProps): ReactElement => (
  <Properties.Tabs
    tabs={["control", "style", "label"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <Base.Sections x>
        <Base.Section title="Appearance">
          <Form.FillField fallback={colorFallbacks.fillColor} />
          <Form.SizeField />
        </Base.Section>
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <Base.Sections x>
        <Base.Section title="Label">
          <Label.Form path={path.label} omit={["hidden", "textStyle"]} multiline />
        </Base.Section>
        {places}
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="control">
      <ButtonTelemForm />
    </Tabs.Content>
  </Properties.Tabs>
);
