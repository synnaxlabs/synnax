// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/textBox/textBox.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import { Text } from "@/text";

const path = deep.path<schematic.TextBoxNodeConfig>();

const WRAP_WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  bounds: { lower: 1, upper: 2000 },
  dragScale: 5,
  endContent: "px",
  integer: true,
};

export const TextBoxForm = (): ReactElement => {
  const autoFitDisabled = Form.useField(path.autoFitDisabled);
  return (
    <Form.Sections x>
      <Form.Section title="Content">
        <Label.NameField />
        <Form.TextField path={path.value} label="Text" padHelpText={false} />
        <Text.FormFields path={path} fallback={Theming.use().colors.gray.l11} />
        <Form.Field path={path.align} label="Alignment" padHelpText={false}>
          {({ value, onChange }) => (
            <Select.Flex.Alignment value={value} onChange={onChange} />
          )}
        </Form.Field>
      </Form.Section>
      <Form.Section title="Appearance">
        <Form.Field
          onChange={(_, { set }) => set(path.autoFitDisabled, true)}
          path={path.inlineSize}
          label="Wrap width"
          padHelpText={false}
        >
          {(p) => (
            <Input.Numeric {...p} {...WRAP_WIDTH_INPUT_PROPS}>
              <Button.Button
                onClick={() => autoFitDisabled.onChange(false)}
                disabled={!autoFitDisabled.value}
                variant="outlined"
                className={CSS.BE("text-box-form", "auto-fit-btn")}
                tooltip={
                  !autoFitDisabled.value
                    ? "Manually enter value to disable auto fit"
                    : "Enable auto fit"
                }
              >
                <Icon.AutoFitWidth />
              </Button.Button>
            </Input.Numeric>
          )}
        </Form.Field>
        <Orientation.Field path={path.orientation} />
      </Form.Section>
    </Form.Sections>
  );
};
