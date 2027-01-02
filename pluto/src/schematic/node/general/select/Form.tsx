// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form } from "@/schematic/node/common/form";
import type { ColorFallbacks, FormProps } from "@/schematic/node/spec";
import { Command } from "@/vis/command";

/** The name of the symbol. */
export const NAME = "Select";

const path = deep.path<schematic.SelectNodeConfig>();

export const colorFallbacks = {
  fillColor: Form.primaryFallback,
} satisfies ColorFallbacks;

export const SelectForm = (props: FormProps): ReactElement => (
  <Form.Command
    {...props}
    stateSection={
      <Command.StateSection>
        <Form.EnumerationField path={path.enumeration} symbolName={NAME} />
        <Command.UnitsField optional />
      </Command.StateSection>
    }
  />
);
