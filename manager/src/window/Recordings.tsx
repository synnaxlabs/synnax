// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Activity } from "@/activity";
import { CSS } from "@/css";
import { Card } from "@/window/Card";

/** The card that lists what a stop of the Core interrupts. */
export const Recordings = (props: Activity.ListProps): ReactElement => (
  <Card scrolls={props.activities.length > 2}>
    <div className={CSS.BE("page", "list")}>
      {props.activities.length > 0 && (
        <Text.Text
          level="small"
          color={9}
          className={CSS.BE("page", "list-title")}
          aria-hidden
        >
          {props.diskFull ? "Not being saved" : "Recording now"}
        </Text.Text>
      )}
      <Activity.List {...props} />
    </div>
  </Card>
);
