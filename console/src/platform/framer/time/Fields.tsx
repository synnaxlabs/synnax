// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/time/Fields.css";

import type { ranger } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Ranger } from "@synnaxlabs/pluto";
import type { StringTimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Edge } from "@/platform/framer/time/edges";
import { SavedData } from "@/platform/saved-data";

const B = "framer-time";

/** The fields that set a time, over the timeline that shows it. */
export const Fields = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box x align="center" className={CSS.BE(B, "bar")}>
    <Text.Text color={9} className={CSS.BE(B, "label")}>
      Time
    </Text.Text>
    {children}
  </Flex.Box>
);

const RANGE_DIALOG = {};

export interface RangeFieldProps {
  value?: ranger.Key;
  onChange: (value: ranger.Key) => void;
}

export const RangeField = ({ value, onChange }: RangeFieldProps): ReactElement => (
  <Ranger.Select
    variant="connected"
    dialogProps={RANGE_DIALOG}
    value={value}
    onChange={onChange}
    className={CSS.BE(B, "picker")}
  />
);

export interface EdgeFieldProps {
  edge: Edge;
  value: StringTimeStamp | undefined;
  onChange: (value: StringTimeStamp) => void;
  /** The other end of the time, for a time that is typed as a length. */
  other?: StringTimeStamp;
  /** The color of the handle that the field moves on the timeline. */
  color: string;
  /** Called with the edge while its field is under the pointer or has the focus. */
  onLight: (edge?: Edge) => void;
  placeholder: string;
}

/** A field for one end of the time, with the mark of its handle on the timeline. */
export const EdgeField = ({
  edge,
  other,
  color,
  onLight,
  ...rest
}: EdgeFieldProps): ReactElement => (
  <div
    className={CSS.BE(B, "edge")}
    style={SavedData.colored(color)}
    onPointerEnter={() => onLight(edge)}
    onPointerLeave={() => onLight(undefined)}
    onFocus={() => onLight(edge)}
    onBlur={() => onLight(undefined)}
  >
    <Input.DateTime
      bound={edge}
      aria-label={edge === "start" ? "Start time" : "End time"}
      anchors={edge === "start" ? { end: other } : { start: other }}
      className={CSS.BE(B, "field")}
      {...rest}
    />
  </div>
);
