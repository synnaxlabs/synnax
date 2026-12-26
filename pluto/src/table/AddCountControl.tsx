// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/AddCountControl.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { strings } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/css";

export interface AddCountControlProps {
  resourceName: "row" | "column";
  onAdd: (count: number) => void;
  className?: string;
}

const COUNT_BOUNDS = { lower: 1, upper: 100 };

export const AddCountControl = ({
  resourceName,
  onAdd,
  className,
}: AddCountControlProps): ReactElement => {
  const [count, setCount] = useState(1);
  return (
    <Flex.Box className={className} x pack align="center" justify="center">
      <Input.Numeric
        value={count}
        onChange={setCount}
        bounds={COUNT_BOUNDS}
        integer
        size="tiny"
        showDragHandle={false}
        className={CSS.B("table-add-count-input")}
        tooltip={`Up to ${strings.count(COUNT_BOUNDS.upper, resourceName)}`}
      />
      <Button.Button
        size="tiny"
        variant="outlined"
        onClick={() => {
          onAdd(count);
          setCount(1);
        }}
        tooltip={`Add ${strings.count(count, resourceName)}`}
      >
        <Icon.Add />
      </Button.Button>
    </Flex.Box>
  );
};
