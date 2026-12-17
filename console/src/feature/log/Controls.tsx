// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/log/Controls.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Log as Base } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

export const Controls = (): ReactElement => {
  const key = Base.useKey();
  const hold = Session.Log.useSelectHold();
  const unseen = Base.useUnseen();
  const dispatch = Session.useDispatch();
  const handleHoldChange = (hold: boolean): void => {
    dispatch(Session.Log.setHold({ key, hold }));
  };
  return (
    <Vis.Controls>
      <div
        className={CSS.cls(
          CSS.BE("log-controls", "hold"),
          hold && Vis.CONTROLS_PINNED_CLASS,
        )}
      >
        <Button.Toggle
          value={hold}
          onChange={handleHoldChange}
          size="small"
          aria-label="Pause scrolling"
          tooltipLocation={location.BOTTOM_LEFT}
          tooltip={
            <Text.Text level="small" color={11}>
              {`${hold ? "Resume" : "Pause"} scrolling`}
              <Shortcut.Text command={Base.HOLD_COMMAND} level="small" />
            </Text.Text>
          }
        >
          {hold ? <Icon.Play /> : <Icon.Pause />}
        </Button.Toggle>
        {hold && unseen && (
          <Status.Indicator
            variant="success"
            aria-label="New lines"
            className={CSS.BE("log-controls", "unseen")}
          />
        )}
      </div>
    </Vis.Controls>
  );
};
Controls.displayName = "Controls";
