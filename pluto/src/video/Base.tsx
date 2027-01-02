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
import { box, type CrudeTimeRange, TimeRange, TimeSpan } from "@synnaxlabs/x";
import {
  type ComponentPropsWithoutRef,
  type ReactElement,
  type ReactNode,
  useEffect,
  useRef,
} from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import {
  codec,
  video,
  type VideoPlayerSpec,
  type VideoSourceSpec,
} from "@/video/aether";
import { type Playback, PlaybackContext } from "@/video/playback";
import { Strip } from "@/video/Strip";
import { Canvas } from "@/vis/canvas";

/** Pauses the video, or plays it on. With no recording, it returns to live. */
export const PAUSE_COMMAND = "video_toggle_pause";
/** Pauses the video, and shows the picture before the one that shows. */
export const STEP_BACK_COMMAND = "video_step_back";
/** Pauses the video, and shows the picture after the one that shows. */
export const STEP_FORWARD_COMMAND = "video_step_forward";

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
  /**
   * The source of the live pictures, and the player of the recorded ones. When the
   * player has a recording, the view shows a time strip under the picture. Without
   * `telem`, the view shows `emptyContent`.
   */
  telem?: { live: VideoSourceSpec; player: VideoPlayerSpec };
  /** The time range that the strip spans at first. Absent follows now. */
  range?: CrudeTimeRange;
  /** Whether the view is on screen. A hidden view does not decode. */
  visible?: boolean;
  /** Shows in place of the picture until the first one arrives. */
  emptyContent?: ReactElement;
  extraContextMenuItems?: ReactNode;
  /**
   * When set, the context menu offers undo and redo for the host document, and the
   * undo and redo keys run them.
   */
  undoRedo?: Menu.UndoRedoItemsProps;
}

/**
 * Shows the newest picture of a video source, or plays its recording. The children read
 * the playback with `usePlayback`.
 */
export const Base = ({
  aetherKey,
  telem,
  range,
  visible = true,
  emptyContent,
  extraContextMenuItems,
  undoRedo,
  className,
  children,
  ...rest
}: BaseProps): ReactElement => {
  const missing = missingDecoder();
  const memoProps = useMemoDeepEqual({
    telem: missing == null ? telem?.live : undefined,
    player: missing == null ? telem?.player : undefined,
    range: range == null ? undefined : new TimeRange(range),
    visible,
    stalenessTimeout: STALENESS_TIMEOUT,
  });
  const [, state, setState, methods] = Aether.use({
    aetherKey,
    type: video.Video.TYPE,
    schema: video.videoStateZ,
    initialState: { region: box.ZERO, ...memoProps },
    methods: video.videoMethodsZ,
  });
  useEffect(() => {
    setState((s) => ({ ...s, ...memoProps }));
  }, [memoProps, setState]);
  const trackRef = useRef<HTMLDivElement>(null);
  const toCanvas = Canvas.useToCanvas();
  // The strip can move and keep its size, which its own observer does not report. The
  // picture above it resizes then, so its report reads the place of the strip too.
  const resizeRef = Canvas.useRegion((region) => {
    const track = trackRef.current;
    const strip =
      track == null
        ? box.ZERO
        : box.construct(toCanvas(box.topLeft(track)), box.dims(track));
    setState((s) => ({ ...s, region, strip }));
  });

  const { empty, unsupported, stale, pictureTime, playback, stripHeight } = state;
  const { playing, hasRecording, gap } = playback;
  let content: ReactNode;
  if (missing != null) content = <Notice {...missing} />;
  else if (unsupported != null)
    content = (
      <Notice
        message={`This computer does not play ${codec.NAMES[unsupported]}`}
        description="Set the camera to H.264 if it offers it."
      />
    );
  else if (!empty) content = null;
  else if (emptyContent != null) content = emptyContent;
  else if (gap) content = <Notice message="Not recorded" />;
  else content = <Notice message={playing ? "Waiting for a keyframe" : "Paused"} />;

  const { step } = methods;
  const toggle = () => (playing ? methods.pause() : methods.play());
  const context: Playback = {
    ...playback,
    toggle,
    returnToLive: () => methods.live(),
    step,
    setSpeed: methods.setSpeed,
    picture: content == null ? { stale, time: pictureTime } : null,
  };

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
        role="figure"
        aria-label="Video"
        tabIndex={-1}
        className={CSS.cls(CSS.B("video"), className)}
        onContextMenu={menuProps.open}
        {...rest}
      >
        {telem != null && <Shortcut.Handler command={PAUSE_COMMAND} onRun={toggle} />}
        {hasRecording && (
          <>
            <Shortcut.Handler
              command={STEP_BACK_COMMAND}
              onRun={() => step(-1)}
              repeat
            />
            <Shortcut.Handler
              command={STEP_FORWARD_COMMAND}
              onRun={() => step(1)}
              repeat
            />
          </>
        )}
        {undoRedo != null && (
          <>
            <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undoRedo.undo} />
            <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={undoRedo.redo} />
          </>
        )}
        <div ref={resizeRef} className={CSS.BE("video", "picture")}>
          {content}
        </div>
        {hasRecording && (
          <Strip
            trackRef={trackRef}
            height={stripHeight}
            methods={methods}
            onRegionChange={(strip) => setState((s) => ({ ...s, strip }))}
          />
        )}
        <PlaybackContext value={context}>{children}</PlaybackContext>
      </div>
    </Menu.ContextMenu>
  );
};
