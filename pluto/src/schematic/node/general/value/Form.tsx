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
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import type { FormProps } from "@/schematic/node/spec";
import { Properties } from "@/vis/properties";
import { Value } from "@/vis/value";

const path = deep.path<schematic.ValueNodeConfig>();

export const ValueForm = ({ tab, onTabChange }: FormProps): ReactElement => {
  const resolve = Color.useResolve();
  const fill = resolve(
    Base.useFieldValue(path.fillColor, { optional: true }) ?? undefined,
  );
  return (
    <Properties.Tabs
      tabs={["telemetry", "style", "label", "redline"]}
      tab={tab}
      onTabChange={onTabChange}
    >
      <Tabs.Content itemKey="style">
        <Base.Sections x>
          <Base.Section title="Appearance">
            <Form.ColorField path={path.strokeColor} label="Stroke" />
            <Form.FillField />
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
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Base.Sections x>
          <Base.Section title="Label">
            <Label.Form path={path.label} />
            <Orientation.Field path={path} hideInner label="Position" />
          </Base.Section>
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Base.Sections x>
          <Value.TelemForm />
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Value.RedlineForm path={path.redline} background={fill} />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
