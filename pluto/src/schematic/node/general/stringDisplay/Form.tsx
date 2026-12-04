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
import { Status } from "@synnaxlabs/lyra/status";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import type { FormProps } from "@/schematic/node/spec";
import { Synnax } from "@/synnax";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const path = deep.path<schematic.StringDisplayNodeConfig>();

const TelemForm = (): ReactElement => {
  const { set } = Base.useContext();
  const { value, onChange } = Base.useField(path);
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const handleSourceChange = (key: channel.Key | null): void => {
    if (primitive.isNonZero(key) && client != null)
      handleError(async () => {
        const { name } = await client.channels.retrieve({ key });
        set(path.tooltip, [name]);
      }, "Failed to retrieve channel");
    onChange({ ...value, channel: key ?? 0 });
  };
  return (
    <Base.Sections x>
      <Base.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            allowNone
            value={value.channel}
            onChange={handleSourceChange}
            query={Form.VARIABLE_CHANNELS}
          />
        </Input.Item>
      </Base.Section>
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

const LabelForm = (): ReactElement => (
  <Base.Sections x>
    <Base.Section title="Label">
      <Label.Form path={path.label} />
      <Orientation.Field path={path} hideInner label="Position" />
    </Base.Section>
  </Base.Sections>
);

const StyleForm = (): ReactElement => (
  <Base.Sections x>
    <Base.Section title="Appearance">
      <Form.ColorField path={path.strokeColor} label="Stroke" />
      <Form.ColorField path={path.textColor} label="Text" />
      <Form.LevelSizeField />
      <Base.NumericField
        path={path.inlineSize}
        label="Width"
        padHelpText={false}
        inputProps={Form.VALUE_WIDTH_INPUT_PROPS}
      />
    </Base.Section>
  </Base.Sections>
);

export const StringDisplayForm = ({ tab, onTabChange }: FormProps): ReactElement => (
  <Properties.Tabs
    tabs={["telemetry", "style", "label"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <StyleForm />
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <LabelForm />
    </Tabs.Content>
    <Tabs.Content itemKey="telemetry">
      <TelemForm />
    </Tabs.Content>
  </Properties.Tabs>
);
