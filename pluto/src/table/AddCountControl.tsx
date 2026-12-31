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
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { strings } from "@synnaxlabs/x";
import { type ReactElement, useId, useRef, useState } from "react";

import { CSS } from "@/css";

export interface AddCountControlProps {
  resourceName: "row" | "column";
  onAdd: (count: number) => void;
  className?: string;
}

const MAX_COUNT = 100;
// The field clamps to its bounds without a word, so the control checks the upper one.
const BOUNDS = { lower: 1, upper: Infinity };

export const AddCountControl = ({
  resourceName,
  onAdd,
  className,
}: AddCountControlProps): ReactElement => {
  const [count, setCount] = useState(1);
  const [messageVisible, setMessageVisible] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const messageID = useId();
  const overLimit = count > MAX_COUNT;

  const handleChange = (next: number): void => {
    setCount(next);
    setMessageVisible(next > MAX_COUNT);
  };

  const handleAdd = (): void => {
    if (overLimit) {
      inputRef.current?.focus();
      inputRef.current?.select();
      return;
    }
    onAdd(count);
    setCount(1);
  };

  return (
    <Dialog.Frame
      className={className}
      visible={messageVisible}
      onVisibleChange={setMessageVisible}
      openOnFocusOutside
    >
      <Flex.Box x pack align="center" justify="center">
        <Input.Numeric
          ref={inputRef}
          value={count}
          onChange={handleChange}
          onFocus={() => setMessageVisible(overLimit)}
          bounds={BOUNDS}
          integer
          size="tiny"
          showDragHandle={false}
          className={CSS.B("table-add-count-input")}
          status={overLimit ? "error" : undefined}
          aria-invalid={overLimit}
          aria-describedby={messageVisible ? messageID : undefined}
        />
        <Button.Button
          size="tiny"
          variant="outlined"
          onClick={handleAdd}
          tooltip={`Add ${strings.count(count, resourceName)}`}
          hideTooltip={overLimit}
        >
          <Icon.Add />
        </Button.Button>
      </Flex.Box>
      <Dialog.Dialog
        id={messageID}
        role="alert"
        className={CSS.B("table-add-count-message")}
      >
        <Input.HelpText
          variant="error"
          className={CSS.BE("table-add-count-message", "text")}
        >
          {`Add ${strings.count(MAX_COUNT, resourceName)} or fewer at a time`}
        </Input.HelpText>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
