// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/unit/Select.css";

import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select as BaseSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { unit } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { options } from "@/unit/options";

/** Props for {@link Select}. */
export interface SelectProps extends Omit<
  BaseSelect.SingleSimpleProps<string>,
  | "resourceName"
  | "searchName"
  | "children"
  | "footer"
  | "value"
  | "onChange"
  | "allowNone"
  | "dialogProps"
> {
  /** The unit that a person picked, or empty for Auto. */
  value: string;
  /** Called with the symbol of the picked unit, or with empty text for Auto. */
  onChange: (units: string) => void;
  /** The units of the numbers. The options are those that one of them converts to. */
  sources: readonly string[];
  /** The unit that Auto shows. Absent offers no Auto. */
  auto?: string;
  /**
   * Whether the trigger reads as the text around it: no box at rest, no caret, and no
   * Auto badge.
   */
  inline?: boolean;
}

const DIALOG_PROPS = { className: CSS.BE("unit-select", "dialog") };

const autoLabel = (auto: string): string => (auto === "" ? "No unit" : auto);

/** A dropdown of the units that some numbers convert to. */
export const Select = ({
  value,
  sources,
  auto,
  inline = false,
  className,
  triggerProps,
  ...rest
}: SelectProps): ReactElement => {
  const units = options(sources);
  const selected = unit.normalize(value);
  // Text that Synnax does not know stays in the field until a person picks a unit.
  const unlisted = selected !== "" && !units.some((u) => u.symbol === selected);
  const badge = <Input.AutoBadge />;
  return (
    <BaseSelect.Simple<string>
      resourceName="unit"
      {...rest}
      value={selected}
      className={CSS.cls(
        className,
        CSS.B("unit-select"),
        inline && CSS.BM("unit-select", "inline"),
      )}
      triggerProps={
        inline ? { variant: "shadow", hideCaret: true, ...triggerProps } : triggerProps
      }
      dialogProps={DIALOG_PROPS}
      footer={
        auto != null && (
          <BaseSelect.Item
            itemKey=""
            textValue="Auto"
            label={
              inline ? (
                autoLabel(auto)
              ) : (
                <>
                  {autoLabel(auto)}
                  {badge}
                </>
              )
            }
          >
            <Icon.Auto />
            <Text.Text>
              {autoLabel(auto)}
              {badge}
            </Text.Text>
            <BaseSelect.ItemDescription>
              Follows the channel. Best for most needs.
            </BaseSelect.ItemDescription>
          </BaseSelect.Item>
        )
      }
    >
      {unlisted && <BaseSelect.Item itemKey={selected}>{selected}</BaseSelect.Item>}
      {units.map(({ symbol, name, aliases }) => (
        <BaseSelect.Item
          key={symbol}
          itemKey={symbol}
          textValue={[symbol, name, ...aliases].join(" ")}
          label={symbol}
        >
          {symbol}
          <Text.Text color={9} className={CSS.BE("unit-select", "name")}>
            {name}
          </Text.Text>
        </BaseSelect.Item>
      ))}
    </BaseSelect.Simple>
  );
};
