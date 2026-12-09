# Contributing to the TypeScript client library

First, please read our [contribution guidelines](../../CONTRIBUTING.md) and the
TypeScript [build document](../../docs/tech/typescript/build.md) for information on
developing in the Synnax repository with TypeScript.

## Build and test

Run these commands from the root of the monorepo. Each one first builds the packages
that the client imports: Alamos, Freighter, and X.

```shell
pnpm build:client
pnpm check-types:client
```

Synnax's TypeScript client unit tests are written with [Vitest](https://vitest.dev/).
Most tests connect to a running Core, at `SYNNAX_TEST_HOST` and `SYNNAX_TEST_PORT`, or
`localhost:9090` when they are not set:

```shell
pnpm test:client
```

To check code for linting errors, please run the following command in the `client/ts`
directory:

```bash
pnpm lint
```

Finally, if changes to the code warrant changing the documentation website, please edit
the pages on the [TypeScript client](../../site/docs/src/docs/reference/client/)
