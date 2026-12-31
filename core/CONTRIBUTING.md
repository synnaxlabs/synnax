# Contributing to Synnax server

## Development environment setup

To get started contributing to Server, read the development environment setup guide for
[macOS](../docs/tech/setup-macos.md) or [windows](../docs/tech/setup-windows.md).

## Starting a development server

The easiest way to develop with synnax is to start an insecure, memory-backed server.
Run the following command in the `core` directory of the repository:

```bash
go run -buildvcs=true . start --listen localhost:9090 --verbose --insecure --mem \
  --password synnax-test-password
```

With `-buildvcs=true`, the Console shows the commit that the Core was built from.

As a shorthand, you can also run

```bash
go run -buildvcs=true . start -vmi --password synnax-test-password
```

## Running the test suite

To run the test suite, run the following command from the `core` directory of the
repository:

```bash
go tool ginkgo -r
```

This will run every test suite in the Core codebase. You can also run a test suite for a
specific package by running `go tool ginkgo` in the directory of that package.
