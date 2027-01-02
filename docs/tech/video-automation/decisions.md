# Automated docs videos: locked decisions

Docs videos are produced by the studio package (`studio/`): scripted Console sessions
in, Screen Studio-grade MP4 pairs out. `studio/README.md` documents the shipped pipeline
and `studio/AUTHORING.md` the authoring rules. This file records the decisions behind
that design, the alternatives they rejected, and the provenance of the cinematography
constants in `studio/src/director/constants.ts`. `shot-list.md` lists the docs videos to
produce.

## Decisions

**Capture is clock-stepped screenshots.** Playwright `page.clock` plus a Web Animations
stepper advance app time one frame at a time; CDP `Page.captureScreenshot` writes a
lossless PNG per tick at `deviceScaleFactor` 2. The motion of the Console is independent
of machine load. Live data arrives in real time, so a script that waits on it exports
`live`, which gives each frame a least share of real time.

**Capture draws on the GPU.** Playwright's default headless browser draws in software,
where reading back one 3200x1800 frame took 150 ms of a 167 ms tick. The full browser in
headless mode takes about 50 ms with the same call on a Mac, and the frames look the
same. With the browser's frame rate limit off, the call does not wait for the next
refresh of the screen and takes about 27 ms. A worker that draws slowly then misses the
call, so each frame first waits for two animation frames in every worker that draws. One
is not enough when the browser draws in software. On a machine with no GPU, the full
browser draws in software at about the old speed.

**The capture session sets the page's scale itself.** A CDP session that did not set the
device scale takes its screenshots at the scale of the screen. A clip can scale them up,
but it also resets the page's pixel ratio to that of the screen, which is 1 in headless
mode, and the Console then draws its plots at half resolution.

**A capture keeps every edge 1 px wide.** At a pixel ratio of 2, the theme sets the
width of its borders and shadow edges to 0.5 px. The scale that the session sets draws
such a shadow at 0.5 px but such a border at 1 px, so the rig sets the width back to 1
px. A scale set at launch draws both at 0.5 px, which would change the look of every
video.

**The cursor is synthesized in post.** Nothing cursor-shaped renders during capture. The
rig logs input events to the timeline; the director draws the path from them. The
sprites are own artwork, never OS cursor bitmaps.

**The compositor is Remotion.** PNG sequence as source, the camera as a CSS transform,
cursor and ripples as React components.

**Renders draw on the GPU, except on Linux.** Remotion draws in software by default. The
two do not match byte for byte, but a GPU video scores SSIM 0.999 against a software
one. CI renders on Linux machines with no GPU, so Linux keeps the default.

**The effect math is ported conceptually from Cap, never copied.** Cap is AGPL; the
constants below are re-derived, and the implementation is ours.

**All cinematography policy lives in the director.** `timeline/` and `director/` are
pure and unit-tested; `capture/` owns Playwright and `remotion/` owns compositing. The
compositor mechanically applies director output.

**Capture size is 1600x900 CSS px.** At that size the Console reads at the scale of a
desktop window. At 1080x608 it filled the frame like a zoomed-in browser. In an 800 px
docs column, range names in the wide shot stay readable at 1600 and are not at 1920, and
zoomed text reads the same at both.

**Zoom budget.** A zoom `z` stays crisp only while
`z <= (CSS width * dsf) / output width`. The default dsf-2 capture rendered at 1080p
keeps zooms to 1.67x pixel-perfect, which covers the 1.4x to 1.8x depth product videos
use for normal steps ([Cap](https://github.com/CapSoftware/Cap) defaults to 1.5x,
[Screenify](https://www.screenify.studio/blog/2026-04-10-auto-zoom-screen-recording) to
2x). A 1440 capture would cap it at 1.5x. Deeper crisp zooms need `--dsf 3`.

**Shots open wide, zoom on the area of work, and close wide.** A docs reader does not
know the Console, so the first beat shows all of it
([OpenScreen](https://mintlify.wiki/siddharthvaddem/openscreen/guides/creating-demos),
and Screen Studio starts unzoomed unless a zoom starts on frame 0, per its
[changelog](https://screen.studio/changelog)). Zooms are authored per region, never per
click, and the last beat returns to the full frame on the result, as Linear's changelog
videos return to their opening frame.

**The camera pans only as far as it must.** Inside a zoom it holds while the cursor's
target, with margin, stays in the crop, and moves the crop the minimum distance when the
target leaves it, starting as the cursor departs.
[Arcade](https://docs.arcade.software/kb/build/interactive-demo/edit/pan-and-zoom) pans
by moving a frame of the same size. Cap's dead zone recenters on the focus instead,
which would pull a framed dialog off center for a click near its edge.

**Encode.** H.264 yuv420p, explicit bt709 tags, 60fps. Supersampling from a
higher-resolution capture is the chroma-subsampling mitigation.

**No audio.** Docs videos render `muted loop`, so narration and TTS are out of scope.

## Rejected

- **Playwright `recordVideo` and CDP screencast**: hardcoded 1 Mbps VP8, variable frame
  rate, and a silent 800x450 downscale. The quality floor is far below the bar.
- **`HeadlessExperimental.beginFrame` (BeginFrameControl)**: the strongest determinism
  guarantee, but macOS-unsupported and confined to a legacy binary. It stays the Linux
  CI fallback if residual nondeterminism appears.
- **Real-time capture** (Xvfb + x11grab, macOS ScreenCaptureKit): drops frames under
  load. Useful for quick previews, never for final renders.
- **MediaRecorder / `getDisplayMedia`**: variable frame rate and silent frame drops.
- **Motion Canvas and a pure ffmpeg filtergraph**: neither reaches the polish bar
  without rebuilding the compositor anyway.

## Known limitation

Live telemetry runs on wall time while the video runs in virtual time, so a point pinned
early scrolls off before a later beat. A simulator that takes its time from the capture
clock is what would close the seam.

## Provenance

The constants in `studio/src/director/constants.ts` come from three hard sources.

**Screen Studio's own landing bundle** ships the literal spring presets of its in-app
cursor engine: `https://screen.studio/_next/static/chunks/9764-19903045e53be0b5.js`
(module 27647: 170/50/3, **470/70/3**, **530/40/1**, 340/60/3; click scale interpolated
over [0.8, 1]). Its [guide](https://screen.studio/guide) and
[changelog](https://screen.studio/changelog) date the effects (motion-blur engine
2.25.18, ripple 2.26.0, shortcut timeline 2.22.0).

**Cap** (AGPL, read for behavior only) encodes the same recipe in concrete numbers:
[cursor_interpolation.rs](https://github.com/CapSoftware/Cap/blob/main/crates/rendering/src/cursor_interpolation.rs)
(500 ms click lookahead, 175 ms stiffen, phase lead c/k),
[zoom_spring.rs](https://github.com/CapSoftware/Cap/blob/main/crates/rendering/src/zoom_spring.rs)
(8 ms simulation steps, dead-zone follow, pre-aim while zoomed out),
[configuration.rs](https://github.com/CapSoftware/Cap/blob/main/crates/project/src/configuration.rs)
(camera spring 200/40/2.25, edge snap),
[recording.rs](https://github.com/CapSoftware/Cap/blob/main/apps/desktop/src-tauri/src/recording.rs)
(auto-zoom segments at click-0.3 s to click+2.5 s, 2.0x, merged at 2.5 s gaps), and
[layers/cursor.rs](https://github.com/CapSoftware/Cap/blob/main/crates/rendering/src/layers/cursor.rs)
(click shrink 0.8x over 130 ms, idle fade, velocity smear).

**The reverse-engineered Screen Studio project format** in
[crafter-station/open-screenstudio](https://github.com/crafter-station/open-screenstudio/blob/main/docs/TECHNICAL_PLAN.md)
confirms the record-time channels: 120 Hz cursor samples, spring 470/70/3, cursor size
1.5x, `follow-cursor` zoom with `snapToEdges` 0.25.

Supporting math: minimum-jerk travel is Flash and Hogan, _The coordination of arm
movements_, J. Neurosci. 5(7), 1985. Spring parameters use the react-spring convention
(omega0 = sqrt(k/m), zeta = c / 2*sqrt(k*m)).

The studio's values diverge where captured app footage asked for it: a softer camera
spring (130/42/3), a shorter post-click hold, rect-fitted zoom amounts rather than a
fixed 2.0x (the director knows the element's bounding rect and Screen Studio does not),
and minimal-pan follow instead of a recentering dead zone.
