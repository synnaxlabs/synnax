// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/project/GlobalSection.css";

import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const B = "global-section";

export interface GlobalSectionProps extends Pick<
  Tree.PartProps,
  "root" | "onMove" | "children"
> {
  /** The key of the toolbar that the section sits in. */
  toolbar: string;
}

/**
 * The section at the bottom of a toolbar that holds the tree of the Global records. It
 * starts closed, keeps its state across sessions, and opens when a drag rests on it.
 */
export const GlobalSection = ({
  toolbar,
  children,
  ...rest
}: GlobalSectionProps): ReactElement => {
  const open = Session.Project.useSelectGlobalOpen(toolbar);
  const dispatch = Session.useDispatch();
  const handleOpenChange = (open: boolean) =>
    dispatch(Session.Project.setGlobalOpen({ toolbar, open }));
  return (
    <Tree.Part
      {...rest}
      tier={null}
      aria-label="Global"
      className={CSS.cls(CSS.B(B), open && CSS.BM(B, "open"))}
      onDragRest={open ? undefined : () => handleOpenChange(true)}
    >
      <Header.Group
        size="medium"
        open={open}
        onOpenChange={handleOpenChange}
        className={CSS.BE(B, "header")}
      >
        <Icon.Core className={CSS.BE(B, "icon")} />
        Global
      </Header.Group>
      {open && <div className={CSS.BE(B, "body")}>{children}</div>}
    </Tree.Part>
  );
};
