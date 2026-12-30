// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { createFormPath } from "@/label/queries";

export interface FieldsProps {
  /**
   * Puts a label above the name and focuses it, as in a dialog that creates a label.
   * Defaults to false.
   */
  labeled?: boolean;
}

const LABELED_INPUT_PROPS = { autoFocus: true } as const;

const BARE_INPUT_PROPS = {
  placeholder: "Name",
  "aria-label": "Label name",
  full: "x",
} as const;

/** The color and the name of a label on one line, for the enclosing label form. */
export const Fields = ({ labeled = false }: FieldsProps): ReactElement => (
  <Flex.Box x align={labeled ? "end" : "center"} gap="medium">
    <Form.Field path={createFormPath.color} showLabel={false} padHelpText={false}>
      {(p) => <Color.Swatch aria-label="Label color" {...p} />}
    </Form.Field>
    <Form.TextField
      path={createFormPath.name}
      showLabel={labeled}
      padHelpText={labeled}
      grow
      inputProps={labeled ? LABELED_INPUT_PROPS : BARE_INPUT_PROPS}
    />
  </Flex.Box>
);
