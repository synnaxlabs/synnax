// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/video/Video.css";

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { box, TimeSpan } from "@synnaxlabs/x";
import {
  type ComponentPropsWithoutRef,
  type ReactElement,
  type ReactNode,
  useEffect,
} from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { codec, video, type VideoSourceSpec } from "@/video/aether";
import { SignContext } from "@/video/Sign";
import { Canvas } from "@/vis/canvas";

/** Pauses the video, or returns it to live. */
export const PAUSE_COMMAND = "video_toggle_pause";

const STALENESS_TIMEOUT = TimeSpan.seconds(2).nanoseconds;

interface NoticeProps {
  message: string;
  description?: string;
}

const Notice = ({ message, description }: NoticeProps): ReactElement => (
  <Status.Summary
    center
    level="h3"
    variant="disabled"
    hideIcon
    message={message}
    description={description}
    className={CSS.BE("video", "notice")}
  />
);

// A browser hides its decoder from a page with no secure connection.
const missingDecoder = (): NoticeProps | null => {
  if (typeof VideoDecoder !== "undefined") return null;
  if (!window.isSecureContext)
    return {
      message: "Video needs a secure connection",
      description: "Open the Console over HTTPS, or use the desktop Console.",
    };
  return {
    message: "This browser does not play video",
    description: "Update the browser, or use the desktop Console.",
  };
};

export interface BaseProps extends ComponentPropsWithoutRef<"div"> {
  aetherKey?: string;
  /** The source of the pictures. Without one, the view shows `emptyContent`. */
  telem?: VideoSourceSpec;
  /** Whether the view is on screen. A hidden view does not decode. */
  visible?: boolean;
  /** Whether the view stays at its picture. */
  paused?: boolean;
  /** Receives a request to pause or return to live. */
  onPausedChange?: (paused: boolean) => void;
  /** Shows in place of the picture until the first one arrives. */
  emptyContent?: ReactElement;
  extraContextMenuItems?: ReactNode;
  /**
   * When set, the context menu offers undo and redo for the host document, and the
   * undo and redo keys run them.
   */
  undoRedo?: Menu.UndoRedoItemsProps;
}

/** Shows the newest picture of a video source. A `Sign` within it says its age. */
export const Base = ({
  aetherKey,
  telem,
  visible = true,
  paused = false,
  onPausedChange,
  emptyContent,
  extraContextMenuItems,
  undoRedo,
  className,
  children,
  ...rest
}: BaseProps): ReactElement => {
  const missing = missingDecoder();
  const memoProps = useMemoDeepEqual({
    telem: missing == null ? telem : undefined,
    visible,
    paused,
    stalenessTimeout: STALENESS_TIMEOUT,
  });
  const [, state, setState] = Aether.use({
    aetherKey,
    type: video.Video.TYPE,
    schema: video.videoStateZ,
    initialState: { region: box.ZERO, ...memoProps },
  });
  useEffect(() => {
    setState((s) => ({ ...s, ...memoProps }));
  }, [memoProps, setState]);
  const resizeRef = Canvas.useRegion((b) => setState((s) => ({ ...s, region: b })));

  const { empty, unsupported, stale, pictureTime } = state;
  let content: ReactNode;
  let hasPicture = false;
  if (missing != null) content = <Notice {...missing} />;
  else if (unsupported != null)
    content = (
      <Notice
        message={`This computer does not play ${codec.NAMES[unsupported]}`}
        description="Set the camera to H.264 if it offers it."
      />
    );
  else if (!empty) hasPicture = true;
  else if (emptyContent != null) content = emptyContent;
  else content = <Notice message={paused ? "Paused" : "Waiting for a keyframe"} />;

  const { className: menuClassName, ...menuProps } = Menu.useContextMenu();
  const menuContent = () => (
    <Menu.Menu>
      {undoRedo != null && <Menu.UndoRedoItems {...undoRedo} />}
      {undoRedo != null && extraContextMenuItems != null && <Menu.Divider />}
      {extraContextMenuItems}
    </Menu.Menu>
  );

  return (
    <Menu.ContextMenu className={menuClassName} menu={menuContent} {...menuProps}>
      <div
        ref={resizeRef}
        role="figure"
        aria-label="Video"
        tabIndex={-1}
        className={CSS.cls(CSS.B("video"), className)}
        onContextMenu={menuProps.open}
        {...rest}
      >
        {onPausedChange != null && (
          <Shortcut.Handler
            command={PAUSE_COMMAND}
            onRun={() => onPausedChange(!paused)}
          />
        )}
        {undoRedo != null && (
          <>
            <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undoRedo.undo} />
            <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={undoRedo.redo} />
          </>
        )}
        {content}
        <SignContext value={hasPicture ? { paused, stale, pictureTime } : null}>
          {children}
        </SignContext>
      </div>
    </Menu.ContextMenu>
  );
};
