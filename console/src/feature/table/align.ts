// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { location } from "@synnaxlabs/x";

interface Option<K> {
  key: K;
  name: string;
  Icon: Icon.FC;
}

export const ALIGN_X: Option<location.XY["x"]>[] = [
  { key: "left", name: "Left", Icon: Icon.TextAlign.Left },
  { key: "center", name: "Center", Icon: Icon.TextAlign.Center },
  { key: "right", name: "Right", Icon: Icon.TextAlign.Right },
];

export const ALIGN_Y: Option<location.XY["y"]>[] = [
  { key: "top", name: "Top", Icon: Icon.Align.Top },
  { key: "center", name: "Middle", Icon: Icon.Align.YCenter },
  { key: "bottom", name: "Bottom", Icon: Icon.Align.Bottom },
];
