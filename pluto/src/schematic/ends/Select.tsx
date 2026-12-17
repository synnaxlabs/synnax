// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Select as Base } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

/** NAMES holds the name the Console shows for each ends look. */
const NAMES: Record<schematic.Ends, string> = {
  plain: "Plain",
  welded: "Welded",
  flanged: "Flanged",
  socket_weld: "Socket weld",
  tri_clamp: "Tri clamp",
  grooved: "Grooved",
  compression: "Compression",
};

/** DEFAULT is the key of the option that takes the schematic's ends. */
const DEFAULT = "default";

type Key = schematic.Ends | typeof DEFAULT;

export interface SelectProps extends Omit<
  Base.SingleSimpleProps<Key>,
  "children" | "resourceName" | "value" | "onChange"
> {
  value: schematic.Ends | undefined;
  onChange: (value: schematic.Ends | undefined) => void;
  /** inherits adds an option that takes the schematic's ends, which reads as an
   * absent value. */
  inherits?: boolean;
  /** inherited names the option that inherits, after what it takes the ends from. */
  inherited?: string;
  /** mixed is whether the ends differ across the items, so no option is marked and the
   * field shows Mixed. */
  mixed?: boolean;
}

/** Select picks how pipes join a part: one of the ends looks, or the schematic's. */
export const Select = ({
  value,
  onChange,
  inherits = false,
  inherited = "Schematic default",
  mixed = false,
  triggerProps,
  ...rest
}: SelectProps): ReactElement => (
  <Base.Simple<Key>
    {...rest}
    resourceName="pipe end"
    value={mixed ? undefined : (value ?? (inherits ? DEFAULT : undefined))}
    onChange={(key: Key) => onChange(key === DEFAULT ? undefined : key)}
    triggerProps={mixed ? { ...triggerProps, placeholder: "Mixed" } : triggerProps}
  >
    {inherits && <Base.Item itemKey={DEFAULT}>{inherited}</Base.Item>}
    {(Object.keys(NAMES) as schematic.Ends[]).map((key) => (
      <Base.Item key={key} itemKey={key}>
        {NAMES[key]}
      </Base.Item>
    ))}
  </Base.Simple>
);
