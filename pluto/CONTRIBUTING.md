# Contributing to Pluto

## Development environment setup

To get started contributing to Pluto, read the development environment setup guide for
[macOS](../docs/tech/setup-macos.md) or [Windows](../docs/tech/setup-windows.md).

## Running the development server

Before running the development server, you must build the upstream dependencies. To do
this, run the following command from the root of the repository:

```bash
pnpm build:pluto
```

Then, to start the Vite development server of Pluto, run the following command from the
root of the repository:

```bash
pnpm dev:pluto
```

If you make a change to an upstream dependency, you will need to rebuild it in order for
the changes to reflect in the development server. For more information on this process,
see the [TypeScript Build Guide](../docs/tech/typescript/build.md).

## Running the tests

To run the tests, run the following command from the root of the repository:

```bash
pnpm test:pluto
```

To run a subset of tests, move into the `pluto` directory and run the following command:

```bash
pnpm test MY_FILTER
```

Where `MY_FILTER` is a string that matches the name of the test suite you want to run.
For example, to test the `Use` components, you would run:

```bash
pnpm test Use
```

## Building the library

To build the library, run the following command from the root of the repository:

```bash
pnpm build:pluto
```

## Codebase structure

Pluto maintains a flat directory structure that leverages ES modules as isolated units
of functionality.

### Module naming conventions and imports

Naming conventions are scoped to a module, meaning that a component's name is only
unique within the module it is defined in. For example, a color swatch component is
within the `color` folder in a file called `Swatch.tsx` and the component is named
`Swatch`. When using the component in another module, we would import it as follows:

```tsx
import { Color } from "@/color";

const MyComponent = () => {
  return <Color.Swatch value={{ type: "fixed", value: [0, 0, 0, 1] }} />;
};
```

### The worker component tree

**TL;DR - Modules with uppercase names i.e. `Color` are only usable in the main thread,
and modules with lowercase names i.e. `color` are usable in both the main and worker
threads.**

You may have noticed that the case of the module name is different from that of its
parent folder. This is intentional. Pluto heavily leverages web-workers to do data
fetching, heavy computations, and rendering. To implement this functionality, we've
developed an internal framework called [Aether](src/aether) that mirrors specific parts
of the React component tree in a web-worker.

This means that we often have tightly paired component definitions; one exists in the
main thread and the other exists in the worker thread. For example, we have a `LinePlot`
component that defines the structure of the plot in the main thread and a `LinePlot`
component that performs the line rendering in the worker thread.

As `tsx` files cannot be imported into web-workers, we need to be careful about the
imports we use in different sections of the codebase. To help with this, we've
established a "case-convention" for modules that are safe to be used in web-workers.

Uppercase modules, like the `Color` module above, are **only** usable in the main
thread, and are uppercase to satisfy the `jsx` compiler. Lowercase modules, like the
`color` module, are safe to be used in both the main and worker threads.

This means that we **often have modules with the same name, but different casing**. For
example, the `Color` module from `@/color` contains React components like the
`Color.Swatch` and `Color.Editor` which cannot be used in web-workers. The `color`
module from `@/color/aether` holds the worker code, such as `color.resolve` and
`color.SeriesProvider`. A worker-safe module lives in its own folder, so it never
imports a `tsx` file.

This means that uppercase (main thread) modules are typically **extensions** of the
lowercase (worker thread) modules.

### Z-indexing

| Name                     | Z-index | Notes                                                                                |
| ------------------------ | ------- | ------------------------------------------------------------------------------------ |
| Lower 2D Canvas          | 0       | Used for items that should render below the upper 2D and GL canvases such as `Axes`. |
| GL Canvas                | 1       | WebGL rendering for lines.                                                           |
| Lower Schematic Elements | 2       | Below the upper 2D canvas.                                                           |
| Upper 2D Canvas          | 2       | Upper 2D canvas for rendering items above other canvases, such as tooltips.          |
| HTML Legend              | 4       | Above the upper and lower 2D canvases.                                               |
| Upper Schematic Elements | 4       | Above the upper P&ID elements.                                                       |
| Dropdown                 | 5       | Above everything except for tooltips.                                                |
| Dropdown Input           | 6       | Above the dropdown to ensure shadows and border are ok.                              |
| Mosaic Mask              | 7       | Above everything but below tooltips and context.                                     |
| Context Menu             | 8       | Above everything but below tooltips.                                                 |
| Default HTML Tooltips    | 9       | Strictly above everything.                                                           |
