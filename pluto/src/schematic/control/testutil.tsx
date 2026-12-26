// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import { Provider, type ProviderProps } from "@/schematic/control/Provider";
import { Control } from "@/telem/control";
import { Diagram } from "@/vis/diagram";

export interface TestProviderProps
  extends PropsWithChildren, Pick<ProviderProps, "colors"> {
  /** disabled bars a person from taking control. */
  disabled?: boolean;
  editable?: boolean;
}

/** TestProvider is the controller and the control store of a schematic in view mode. */
export const TestProvider = ({
  colors,
  disabled,
  editable = false,
  children,
}: TestProviderProps): ReactElement => (
  <Control.Controller name="Schematic" authority={1} disabled={disabled}>
    <Provider colors={colors}>
      <Diagram.Context value={{ ...Diagram.useContext(), editable }}>
        {children}
      </Diagram.Context>
    </Provider>
  </Control.Controller>
);
