# Studio

Automated production pipeline for Synnax docs videos: scripted Console sessions in,
Screen Studio-grade MP4s out. The decisions behind the design, and the provenance of the
cinematography constants, live in `docs/tech/video-automation/decisions.md`.

## Pipeline

```
video script (scripts/*.ts)
   -> capture   deterministic clock-stepped Playwright session:
                lossless PNG per 60fps tick + input-event timeline
   -> director  pure math: event timeline -> virtual camera + synthetic cursor
   -> compositor  Remotion: zoom/pan, cursor sprite, click ripples
   -> encode    H.264 yuv420p, bt709, 60fps
```

The timeline (`src/timeline/`) is the source-agnostic contract: producers other than the
capture rig (hand-authored promo compositions) can feed the same director and
compositor.

Layering rule: `timeline/` and `director/` are pure and must not import Playwright or
Remotion. `capture/` owns Playwright; `remotion/` owns compositing; `fixtures/` owns
environment provisioning (the ephemeral core, pre-staged telemetry); `cli/` glues. All
cinematography policy (springs, zoom amounts, motion blur, idle fade) lives in the
director so it is unit-testable; the compositor mechanically applies director output.

The package exports one namespace per module (`capture`, `director`, `fixtures`,
`timeline`), matching the monorepo convention. Video scripts consume that surface:

```ts
import { capture, fixtures } from "@/index";

export default async (session: capture.CaptureSession) => {
  await fixtures.createRanges(["Hotfire 09"]);
  await capture.logIn(session);
};
```

## Prerequisites

Requires a `core/synnax` binary with the Console inside. A capture shows the Console
that its own Core serves, so the two always match. From the repo root:

```bash
pnpm build:console-vite
cp -R console/dist/* core/pkg/console/dist/
cd core && go build -o synnax .
```

Build both again after a change to the Console or the Core. Pass `--core-bin <path>`, or
set `SYNNAX_CORE_BIN`, when the binary is somewhere else.

To work on a script and the Console together, start a dev server
(`pnpm dev:console-vite`) and pass its URL with `--url http://localhost:5173`. Build the
Core from the same worktree: the Console can fail to read what a Core from another
branch returns, and then drops its palette commands without an error. A script that
exports `devServer = true` shows a part that only a dev server draws, such as the list
of Cores, so it fails at once without `--url`.

A script that exports `desktop = true` shows the Console as Synnax Desktop, so it needs
a dev server built for Desktop:
`cd console && VITE_DESKTOP=true pnpm dev-vite --port 5175`. Pass `--desktop-url` when
it is not on localhost:5175. The page stands in for the Desktop shell and reports the
capture core as the embedded one. A capture fails if the Console asks the shell for
anything else. A script that exports `os = "Windows"` shows the Console as it looks on
Windows, with its shortcut keys. The default is macOS.

A script that exports `live = true` gives every recorded frame at least 170 ms of real
time. Use it when a script waits on a live event, such as a valve that an Arc automation
opens, so a faster capture does not make the video longer.

The studio manages the core itself. Each capture spawns a fresh in-memory one
(`--no-driver`, logging to `<out>/core.log`) on the studio's port 9095, and stops it
when the capture ends. With `--url`, the Console of the dev server connects to that
core. A batch records both themes at once, so each job takes two ports from there up:
9095 and 9096 for one job. Fixtures pick the port up automatically. Every capture
therefore sees an empty cluster and never contends with the shared dev core on 9090.

That isolation is the point: a long-lived shared core pollutes shots. Stale driver racks
surface warning notifications, integration test runs leave ranges that render as
annotations on any plot whose window overlaps them, and every capture adds a project. So
produce refuses to start if the capture port is already in use. Pass `--core external`
to capture against a running core (9090 unless `--port` says otherwise).

## Producing docs videos

`videos.ts` is the production manifest: one entry per docs video, keyed by the id the
docs site's Video component uses. The CDN serves `docs/<id>/<version>-light.mp4` and
`docs/<id>/<version>-dark.mp4`, where `<version>` hashes the pair. Upload writes each
version and size to `site/common/src/media/videos.json`, where the Video component finds
them. A new version never replaces a file that a docs site serves, so you can upload a
video before the docs that use it ship. Commit `videos.json` with the docs change. Only
an entry here can get a version, so every new docs video needs one.

```bash
# use `pnpm run` for flagged invocations: the bare `pnpm <script>` shorthand
# consumes flags pnpm itself knows (--force, --dry-run, ...)
pnpm batch                # produce every out-of-date manifest entry
pnpm batch ranges         # only ids containing "ranges"
pnpm run batch --rehearse # play scripts without recording, to find broken ones
pnpm run batch --draft    # fast 1080p review renders
pnpm run batch --list     # show what would run
pnpm gallery              # write out/gallery.html for batch review
pnpm run upload --dry-run # preview the CDN upload plan
pnpm upload ranges        # push finals (needs DO_SPACES_KEY / DO_SPACES_SECRET)
pnpm mail <hero id>       # make a letter's hero from a still
pnpm mail <id>:<x>,<y>,<w>  # a letter's feature image of a box of a still, in
                          # CSS pixels of the still
pnpm mail <id>@<s>:<x>,<y>,<w>  # a letter's shot of a video frame, from the
                          # capture that batch --keep-frames left
pnpm clean                # free disk: drop capture frames, keep videos
pnpm run clean --videos   # also drop rendered videos and stamps
pnpm run clean --all      # remove out/ entirely
```

Each night, CI rehearses every script against the Core and Console of `main`. The job
`Rehearse the Studio scripts` fails once for each script that broke since the night
before, and its summary lists every broken script. Its artifact
`studio-rehearsal-screens` holds the screen and the elements where each script stopped.
A script that needs a dev server always fails there.

For each entry, batch captures light and dark at once against fresh ephemeral cores,
renders the pair to `out/videos/<id>-light.mp4` / `-dark.mp4` (the id's slashes
flattened), and stamps `out/<id>/produce.json` with a hash of the script, the modules it
imports from `scripts/`, and options; unchanged entries are skipped on the next run
(`--force` overrides). Engine changes under `src/` leave the hash alone, so re-record by
hand with `--force` when one changes what a shot shows. Captured frames run to gigabytes
per theme, so batch prunes them after a successful render (`--keep-frames` retains them
for `produce --skip-capture` iteration). Draft renders are refused by `pnpm upload`
unless `--allow-draft` is passed.

An entry with `stills` produces stills instead of a video. Its script saves each one
with `session.still(name, regions)`, which also records the box of each named region.
Batch captures both themes, skips the render, and writes the stills to
`out/stills/<id>/<version>/<name>-<theme>.webp`, where `<version>` hashes their content.
It writes the version and the regions to the entry's `regions` path, and fails when the
two themes disagree. Upload serves each still at
`docs/<id>/<version>/<name>-<theme>.webp`, so the CDN never serves a cached old still,
and writes each still's size to `site/common/src/image/sizes.json`, which the sites read
instead of fetching the image. Commit `sizes.json` with the docs change. A page or
release hero is an entry made with `hero(id, script)` in `videos.ts`. It writes its
regions to `site/common/src/hero/stills/<id>.json`, where the docs `Hero` component
finds the still by its id.

## One-off production

For iterating on a single script, outside the manifest:

```bash
# play the script without recording, to check that it works
pnpm run produce --script scripts/line-plot-slope.ts --out out/slope --rehearse

# capture + direct + render
pnpm produce --script scripts/line-plot-slope.ts --out out/slope

# re-render without recapturing
pnpm produce --script scripts/line-plot-slope.ts --out out/slope --skip-capture

# dark theme pair
pnpm produce --script scripts/line-plot-slope.ts --out out/slope-dark --theme dark

# output resolution target (default: 1080p, the width the docs site serves)
pnpm produce --script scripts/line-plot-slope.ts --out out/slope --target 4k
```

## Resolution

Capture happens at `--width x --height` CSS pixels (default 1600x900, 16:9) with device
scale factor `--dsf` (default 2), so native frames are 3200x1800. At 1600 CSS px the
Console reads at the scale of a desktop window, not a zoomed-in browser. `--target`
(`1080p | 1440p | 4k | <pixels>`) sets the rendered video's width independently of the
capture. It defaults to 1080p, the width the docs site serves: a 4k page load is seconds
of video the reader waits through. Targets below native are supersampled, which also
buys zoom headroom: crisp zoom tops out at `(width * dsf) / target`, so a 1080p target
from the default capture keeps zooms to 1.67x pixel-perfect. The camera caps every zoom
at that limit, so a 4k target from the default capture does not zoom. For deeper crisp
zooms, capture with `--dsf 3`: a 1080p target then allows 2.5x.

## Camera

Clicks never zoom. Scripts author the camera: `session.zoom(locator)` opens a zoom that
frames the element's rect plus a margin (amount derived from the rect unless given, and
capped at the crisp limit either way), a list of locators frames the box around them,
and `session.endZoom()` returns to the full frame. Inside a zoom, the camera holds its
framing while the cursor's targets stay in frame, and pans only as far as it must when a
target leaves it. The pan starts when the cursor departs, so the camera and cursor
arrive together. `AUTHORING.md` holds the rules for where to zoom.

The synthetic cursor fades out after sitting still for 0.75s and fades back in the
moment it moves or presses again, matching Screen Studio's idle behavior. The fade is
computed in the director from actual sample motion, so click anticipation and spring
settle count as movement.

## Pacing

`session.setSpeed(factor)` changes presentation speed mid-capture: each output frame
samples `factor` frames of app time, so `> 1` fast-forwards (speed through typing) and
`< 1` is slow motion. Because the clock is virtual, slow motion is exact resampling, not
frame interpolation. Durations passed to `hold`/`type` stay in app time.
`commandPalette` and `searchPalette` accept `{ typeSpeed }` and restore natural speed
before the selection.

## Determinism

Capture steps a virtual clock one frame at a time, in the page and its workers, so the
motion of the Console does not depend on the machine's load. The clock starts at the
time of the capture, so the two videos of a pair can show times a moment apart. The
director and compositor are pure functions of the timeline.

Live data is the exception: it arrives in real time. How far it moves per frame depends
on how fast frames are captured, unless the script exports `live`.
