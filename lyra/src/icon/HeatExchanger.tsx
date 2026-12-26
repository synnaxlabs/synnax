// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { wrapSVGIcon } from "@/icon/Icon";

/** HeatExchanger is the P&ID heat exchanger: a disc cut by the zigzag of its tube. */
export const HeatExchanger = wrapSVGIcon(
  (props) => (
    <svg viewBox="0 0 24 24" fill="currentColor" {...props}>
      <path d="M2.83 10.8 L7.15 5.69 L12 13.21 L16.85 5.69 L21.17 10.8 A9.25 9.25 0 0 0 2.83 10.8Z" />
      <path d="M3.15 14.68 L6.85 10.31 L12 18.29 L17.15 10.31 L20.85 14.68 A9.25 9.25 0 0 1 3.15 14.68Z" />
    </svg>
  ),
  "heat-exchanger",
);
