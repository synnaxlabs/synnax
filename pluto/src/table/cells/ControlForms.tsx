// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { Color } from "@/color";
import { Enumeration } from "@/enumeration";
import { CONTROL_NAMES } from "@/table/cells/Controls";
import { ArrangeContent, colorFallbacks, type FormProps } from "@/table/cells/Forms";
import { Button } from "@/vis/button";
import { Command } from "@/vis/command";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const buttonPath = deep.path<table.ButtonCellConfig>();
const setpointPath = deep.path<table.SetpointCellConfig>();
const selectPath = deep.path<table.SelectCellConfig>();

const TABS: Properties.TabKey[] = ["control", "style", "arrange"];

const ColorField = (): ReactElement => (
  <Color.Field
    path={buttonPath.fillColor}
    fallback={colorFallbacks.controlColor(Theming.use())}
  />
);

interface ControlFormProps extends FormProps, PropsWithChildren {
  /** The fields of the style tab before the color. */
  appearance?: ReactNode;
}

const ControlForm = ({
  tab,
  onTabChange,
  appearance,
  fillField,
  bordersSection,
  sizeSection,
  children,
}: ControlFormProps): ReactElement => (
  <Properties.Tabs tabs={TABS} tab={tab} onTabChange={onTabChange}>
    <Tabs.Content itemKey="control">
      <Form.Sections x>{children}</Form.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="style">
      <Form.Sections x>
        <Form.Section title="Appearance">
          {appearance}
          <ColorField />
        </Form.Section>
        {fillField != null && <Form.Section title="Cell">{fillField}</Form.Section>}
        {bordersSection}
      </Form.Sections>
    </Tabs.Content>
    <ArrangeContent>{sizeSection}</ArrangeContent>
  </Properties.Tabs>
);

export const ButtonForm = (props: FormProps): ReactElement => {
  const mode = Form.useFieldValue(buttonPath.mode);
  return (
    <ControlForm
      {...props}
      appearance={
        <Form.TextField path={buttonPath.label} label="Label" padHelpText={false} />
      }
    >
      <Command.StateSection>
        <Enumeration.Field
          path={buttonPath.enumeration}
          draftName={CONTROL_NAMES.button}
        />
      </Command.StateSection>
      <Form.Section title="Command">
        <Command.ChannelField />
      </Form.Section>
      <Form.Section title="Actuation">
        <Form.Field path={buttonPath.mode} label="Mode" padHelpText={false}>
          {({ value, onChange }) => (
            <Button.SelectMode value={value} onChange={onChange} />
          )}
        </Form.Field>
        {/* A momentary button acts for as long as it is held, so it has no delay and no
            confirm. */}
        {mode !== "momentary" && (
          <>
            <Command.DelayField />
            <Command.ConfirmField />
          </>
        )}
      </Form.Section>
      <Form.Section title="Staleness">
        <Staleness.TimeoutField />
      </Form.Section>
    </ControlForm>
  );
};

interface SettableFormProps extends ControlFormProps {
  /** The fields after the command channel. */
  commandFields?: ReactNode;
}

/**
 * The form of a control that follows a state. The children go after the state channel.
 */
export const SettableForm = ({
  commandFields,
  children,
  ...rest
}: SettableFormProps): ReactElement => (
  <ControlForm {...rest}>
    <Command.StateSection>{children}</Command.StateSection>
    <Form.Section title="Command">
      <Command.ChannelField />
      {commandFields}
      <Command.DelayField />
    </Form.Section>
    <Form.Section title="Staleness">
      <Staleness.TimeoutField />
    </Form.Section>
  </ControlForm>
);

export const SetpointForm = (props: FormProps): ReactElement => (
  <SettableForm
    {...props}
    commandFields={<Command.StepField />}
    appearance={
      <>
        <Command.UnitsField />
        <Form.Field path={setpointPath.level} label="Size" padHelpText={false}>
          {(p) => <Select.Text.Level {...p} />}
        </Form.Field>
      </>
    }
  />
);

export const SelectForm = (props: FormProps): ReactElement => (
  <SettableForm {...props}>
    <Enumeration.Field path={selectPath.enumeration} draftName={CONTROL_NAMES.select} />
    <Command.UnitsField optional />
  </SettableForm>
);
