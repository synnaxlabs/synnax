// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import type { ReactElement } from "react";

import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

export interface CoreLabelProps {
  core: Session.Linked.Core;
}

/** Names the Core of a group of panels and shows its link. A click shows the Core. */
export const CoreLabel = ({ core }: CoreLabelProps): ReactElement => {
  const active = Session.Linked.useActive() === core.key;
  return (
    <Button.Button
      variant="text"
      size="medium"
      weight={500}
      textColor={active ? 11 : 9}
      className={CSS.BE("strip", "label")}
      onClick={() => Session.Linked.activate(core.key)}
    >
      <Connection.Indicator />
      {core.name}
    </Button.Button>
  );
};
