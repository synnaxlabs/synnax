// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { deep, type location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";

const path = deep.path<{ label: Label.Config; orientation?: location.Outer }>();

export interface LabelSectionsProps {
  /** showOuterCenter offers Center for a symbol that holds its label inside. */
  showOuterCenter?: boolean;
}

/** LabelSections edits the label of a symbol and the side it sits on. */
export const LabelSections = ({
  showOuterCenter = false,
}: LabelSectionsProps): ReactElement => (
  <Form.Sections x>
    <Form.Section title="Label">
      <Label.Form path={path.label} />
      <Orientation.Field
        path={path}
        hideInner
        label="Position"
        showOuterCenter={showOuterCenter}
      />
    </Form.Section>
  </Form.Sections>
);
