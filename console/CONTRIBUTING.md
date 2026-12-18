# Contributing to Console

## Development environment

To get started contributing to Console, read the development environment setup guide for
[macOS](../docs/tech/setup-macos.md) or [windows](../docs/tech/setup-windows.md).
Console requires both a Node.js and a Rust development environment.

## Running the development server

Before running the development server, you must build Console's upstream dependencies.
To do this, run the following commands from the root of the repository:

```bash
pnpm build:drift
```

and

```bash
pnpm build:pluto
```

Then, to run the development server, execute the following command from the root of the
repository:

```bash
pnpm dev:console
```

If you make a change to an upstream dependency, you will need to rebuild it in order for
the changes to reflect in the development server. For more information on this process,
see the [TypeScript Build Guide](../docs/tech/typescript/build.md).

In Console, it's particularly common to make a change to [Pluto](../pluto), rebuild it,
and see that change reflected in Console.

Typically, you'll also want to run Console in conjunction with the Synnax
[database](../core/README.md) itself, so you can read/write data, create visualizations,
etc. For information on how to start up a Synnax dev database, see the
[contributing guide](../core/CONTRIBUTING.md).

## Building the application

There's typically no need to build the application, as the Synnax CI/CD servers handle
the build and release process. If you do need to build the application, run the
following command from the root of the repository:

```bash
pnpm build:console
```

Note, the build may fail at the very end after outputting a correctly compiled binary.
This is because `tauri` is looking for an environment variable to sign the binary with.
This is not necessary for local development, so you can ignore this error.

## Data persistence

Console stores a snapshot of the application state in order to re-open the application
to the same state it was in when it was last closed. The Tauri app stores this snapshot
in `session.json` in the local app data directory:
`~/Library/Application Support/com.synnaxlabs.dev` on macOS,
`~/.local/share/com.synnaxlabs.dev` on Linux, and `%LOCALAPPDATA%/com.synnaxlabs.dev` on
Windows. Synnax Desktop (`pnpm dev:desktop`) uses `com.synnaxlabs.desktop` in place of
`com.synnaxlabs.dev`. In the browser, it stores the snapshot in the IndexedDB database
`session`. To clear this data, delete `session.json` and, if it exists, the 0.56 store
`persisted-state.json` in the roaming app data directory (`%APPDATA%` on Windows, the
same directory as `session.json` elsewhere). When `session.json` is missing, the Console
reads that old store again. In the browser, delete the site data of the Console.
