// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/log/Controls.css";

import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { Log as Base } from "@synnaxlabs/pluto";
import { location, TimeStamp } from "@synnaxlabs/x";
import type { MouseEvent, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const GoToTime = (): ReactElement => {
  const timeZone = Base.useTimeZone();
  const seek = Base.useSeek();
  return (
    <Input.DateTime
      value={undefined}
      onChange={(time) => seek(new TimeStamp(time))}
      timeZone={timeZone}
      size="small"
      aria-label="Go to a time"
      tooltipLocation={location.BOTTOM_LEFT}
      tooltip={
        <Text.Text level="small" color={11}>
          Go to a time
        </Text.Text>
      }
    >
      <Icon.Time />
    </Input.DateTime>
  );
};

// Stops the log's menu and the browser's own menu on a right click in the controls.
const blockContextMenu = (e: MouseEvent): void => {
  e.preventDefault();
  e.stopPropagation();
};

export const Controls = (): ReactElement => {
  const key = Base.useKey();
  const hold = Session.Log.useSelectHold();
  const newLines = Base.useNewLines();
  const dispatch = Session.useDispatch();
  const handleHoldChange = (hold: boolean): void => {
    dispatch(Session.Log.setHold({ key, hold }));
  };
  return (
    // React sends events from the portaled editor up to the log, which would select,
    // copy, scroll, or open its menu on them.
    <Vis.Controls
      x
      onMouseDown={stopPropagation}
      onCopy={stopPropagation}
      onWheel={stopPropagation}
      onContextMenu={blockContextMenu}
    >
      <GoToTime />
      <Button.Toggle
        value={hold}
        onChange={handleHoldChange}
        size="small"
        aria-label="Pause scrolling"
        className={CSS.cls(hold && Vis.CONTROLS_PINNED_CLASS)}
        tooltipLocation={location.BOTTOM_LEFT}
        tooltip={
          <Text.Text level="small" color={11}>
            {`${hold ? "Resume" : "Pause"} scrolling`}
            <Shortcut.Text command={Base.HOLD_COMMAND} level="small" />
          </Text.Text>
        }
      >
        {hold ? <Icon.Play /> : <Icon.Pause />}
        {hold && newLines > 0 && (
          <Badge.Badge status="success" className={CSS.BE("log-controls", "new-lines")}>
            {`${newLines} new ${newLines === 1 ? "line" : "lines"}`}
          </Badge.Badge>
        )}
      </Button.Toggle>
    </Vis.Controls>
  );
};
Controls.displayName = "Controls";
