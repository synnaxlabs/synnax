// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

export interface CopyValueProps {
  /** What the value is, in the tooltip of its button. */
  name: string;
  children: string;
}

/** A value at the end of a line, with a button that copies it. */
export const CopyValue = ({ name, children }: CopyValueProps): ReactElement => (
  <>
    <Text.Text level="small" color={10} overflow="fade">
      {children}
    </Text.Text>
    <Button.Copy
      variant="text"
      size="tiny"
      textColor={8}
      text={children}
      tooltip={`Copy ${name}`}
    />
  </>
);
