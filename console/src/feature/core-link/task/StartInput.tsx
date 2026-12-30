// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

type Kind = "all" | "time";

/** Props for {@link StartInput}. */
export interface StartInputProps {
  /** The first time to take. Zero takes every stored sample. */
  value: TimeStamp;
  onChange: (value: TimeStamp) => void;
  preview?: boolean;
}

/** Chooses all stored data, or the data from a time on. */
export const StartInput = ({
  value,
  onChange,
  preview,
}: StartInputProps): ReactElement => {
  const kind: Kind = value.isZero ? "all" : "time";
  return (
    <Flex.Box x align="center" wrap>
      <Select.Buttons<Kind>
        value={kind}
        onChange={(next: Kind) =>
          onChange(next === "all" ? TimeStamp.ZERO : TimeStamp.now())
        }
        preview={preview}
      >
        <Select.Item<Kind> itemKey="all">All stored data</Select.Item>
        <Select.Item<Kind> itemKey="time">A time</Select.Item>
      </Select.Buttons>
      {kind === "time" && (
        <Input.DateTime
          value={String(value.valueOf())}
          onChange={(next) => onChange(new TimeStamp(next))}
          bound="start"
          preview={preview}
        />
      )}
    </Flex.Box>
  );
};
