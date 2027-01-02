TypeScript development rules: @../docs/agents/toolchains/typescript.md

CSS rules: @../docs/agents/toolchains/css.md

UI and UX rules: @../docs/agents/ux/principles.md

Status text: @../docs/agents/status.md

# Core management tool

The program "Synnax Core Manager": an icon in the Windows taskbar or the macOS menu bar,
and a window, that control the Core service of the computer. The icon opens a panel on
Windows and a menu of the system on macOS. RFC 0137 holds the design.

- `src-tauri/` (Rust) reads the state folder of the Core, asks the service manager of
  the system, and makes the changes. `src/` (React) only shows its snapshot. Neither one
  connects to the Core: take the `installation` types and parsers from
  `@synnaxlabs/client`, and the words that the Console shows too from
  `@synnaxlabs/client/installation/internal`, never the client itself.
- The pages draw with Lyra only, never Pluto.
- `src/core/action.ts` lists the actions of the icon for both systems. On macOS a page
  with no window (`src/menu`) makes the menu from it, and `menu.rs` draws what it gets.
- A change needs the Core on the other side: the control job on macOS, a
  `synnax service` command on Windows. The log and the support file come from such a
  command on both, with the rights of the user.
- `core/testdata/manager` holds what both sides must agree on: samples of `core.json`,
  `update.json`, and `move.json`, which updates a person sees, the ports that browsers
  block, and the requests. The specs of both read it.
- `core/pkg/manager` embeds the tool in the Core and installs it. A development build of
  the Core holds no tool.

## Work on the pages

`pnpm dev-vite` here serves the pages with pretend data at `http://127.0.0.1:5180`.
`#panel` shows the panel. The menu of macOS shows only in the tool itself. The query
picks what to show: `condition`, `scene`, `question`, and `platform=windows`
(`src/native/testutil/pretend.ts`).

Specs that end in `.browser.spec.tsx` render in Chromium, which Windows uses, and
WebKit, which macOS uses. On macOS, `node scripts/icons.ts` draws the images of the
icon, and the tile icons of the Core and the Driver. `icon.icon` repeats the colors of
the Core tile, so change both.
