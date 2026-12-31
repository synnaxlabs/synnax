// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Label } from "@/schematic/node/common/label";
import type { FormProps } from "@/schematic/node/spec";

const path = deep.path<Pick<schematic.LabeledConfig, "label">>();

export type LabelSectionProps = Pick<FormProps, "places">;

/** LabelSection edits the label of a symbol, beside the places of its items. */
export const LabelSection = ({ places }: LabelSectionProps): ReactElement => (
  <>
    <Form.Section title="Label">
      <Label.Form path={path.label} />
    </Form.Section>
    {places}
  </>
);

/** LabelSections is the Label tab of a symbol. */
export const LabelSections = (props: LabelSectionProps): ReactElement => (
  <Form.Sections x>
    <LabelSection {...props} />
  </Form.Sections>
);
