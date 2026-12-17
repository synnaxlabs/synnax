// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Reads what ended a Core from the text it wrote to stderr.

use serde::Serialize;

/// One call on the stack of the goroutine that ended the Core.
#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct Frame {
    /// The qualified Go function, without its arguments.
    pub function: String,
    /// The source file, as the Go build recorded it.
    pub file: String,
    pub line: u32,
}

/// What ended a Core.
#[derive(Debug, PartialEq)]
pub struct Cause {
    /// What went wrong, for a person to read.
    pub message: String,
    /// The stack of the goroutine that panicked, from the panic site out. Empty when
    /// the Core did not panic.
    pub frames: Vec<Frame>,
}

/// Reads the cause from the Core's stderr: the first line of a Go panic and the stack
/// of its goroutine, or else the last line, which the Core writes as it exits.
/// Libraries log to stderr too, so the first line can be older. It returns None for an
/// empty stderr.
pub fn read(stderr: &str) -> Option<Cause> {
    let lines: Vec<&str> = stderr.lines().collect();
    let Some(at) = lines.iter().position(|l| is_panic(l.trim())) else {
        let last = lines.iter().map(|l| l.trim()).rfind(|l| !l.is_empty())?;
        return Some(Cause {
            message: last.to_string(),
            frames: Vec::new(),
        });
    };
    Some(Cause {
        message: lines[at].trim().to_string(),
        frames: frames(&lines[at + 1..]),
    })
}

fn is_panic(line: &str) -> bool {
    line.starts_with("panic: ") || line.starts_with("fatal error: ")
}

/// Parses the first goroutine after a panic line. Go prints each frame as a function
/// line, then a tab and the `file:line`.
fn frames(lines: &[&str]) -> Vec<Frame> {
    let Some(start) = lines.iter().position(|l| l.starts_with("goroutine ")) else {
        return Vec::new();
    };
    let mut frames = Vec::new();
    let mut rest = lines[start + 1..].iter();
    while let (Some(call), Some(at)) = (rest.next(), rest.next()) {
        let Some(frame) = frame(call, at) else {
            break;
        };
        frames.push(frame);
    }
    // A deferred recover that panics again, as `x/signal` does, puts its own frames and
    // the runtime's `panic` frame above the original panic site.
    match frames.iter().rposition(|f| f.function == "panic") {
        Some(i) => frames.split_off(i + 1),
        None => frames,
    }
}

fn frame(call: &str, at: &str) -> Option<Frame> {
    if call.is_empty() || call.starts_with(char::is_whitespace) || call.starts_with("created by ") {
        return None;
    }
    let at = at.strip_prefix('\t')?;
    let at = at.split_once(" +0x").map_or(at, |(at, _)| at);
    let (file, line) = at.rsplit_once(':')?;
    let function = match call.rfind('(') {
        Some(i) if call.ends_with(')') => &call[..i],
        _ => call,
    };
    Some(Frame {
        function: function.to_string(),
        file: file.to_string(),
        line: line.parse().ok()?,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn frame(function: &str, file: &str, line: u32) -> Frame {
        Frame {
            function: function.to_string(),
            file: file.to_string(),
            line,
        }
    }

    /// The stderr of a Go 1.27 program whose deferred recover panics again with the
    /// same value, as `x/signal` does in a routine.
    const REPANICKED: &str = "\
grpc: an earlier log line
panic: runtime error: invalid memory address or nil pointer dereference [recovered, repanicked]
[signal SIGSEGV: segmentation violation code=0x2 addr=0x0 pc=0x104efee08]

goroutine 35 [running]:
main.(*routine).maybeRecover(...)
\tgopanic/main.go:11
main.(*routine).goRun.func1.1.1()
\tgopanic/main.go:21 +0x34
panic({0x104fa3e18?, 0x104fb4170?})
\truntime/panic.go:859 +0x120
main.work(...)
\tgopanic/main.go:32
main.main.func1()
\tgopanic/main.go:38 +0x8
main.(*routine).goRun.func1.1(0x0?, 0x0?)
\tgopanic/main.go:24 +0x48
created by main.(*routine).goRun in goroutine 1
\tgopanic/main.go:16 +0xa0
";

    #[test]
    fn reads_the_stack_below_a_recover_that_panicked_again() {
        let cause = read(REPANICKED).unwrap();
        assert_eq!(
            cause.message,
            "panic: runtime error: invalid memory address or nil pointer dereference \
             [recovered, repanicked]"
        );
        assert_eq!(
            cause.frames,
            vec![
                frame("main.work", "gopanic/main.go", 32),
                frame("main.main.func1", "gopanic/main.go", 38),
                frame("main.(*routine).goRun.func1.1", "gopanic/main.go", 24),
            ]
        );
    }

    #[test]
    fn reads_the_stack_of_a_plain_panic() {
        let stderr = "panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n\
                      \t/src/main.go:41 +0x104\nexit status 2\n";
        let cause = read(stderr).unwrap();
        assert_eq!(cause.message, "panic: boom");
        assert_eq!(cause.frames, vec![frame("main.main", "/src/main.go", 41)]);
    }

    #[test]
    fn reads_the_goroutine_after_the_runtime_stack_of_a_fatal_error() {
        let stderr = "fatal error: concurrent map writes\n\nruntime stack:\n\
                      runtime.throw({0x1, 0x2})\n\truntime/panic.go:1101 +0x48\n\n\
                      goroutine 7 gp=0x1 m=0 mp=0x2 [running]:\n\
                      internal/runtime/maps.fatal({0x1?, 0x2?})\n\truntime/panic.go:1180 +0x20\n\
                      github.com/synnaxlabs/x/store.(*Store).Set(...)\n\tx/store/store.go:20\n";
        let cause = read(stderr).unwrap();
        assert_eq!(cause.message, "fatal error: concurrent map writes");
        assert_eq!(
            cause.frames,
            vec![
                frame("internal/runtime/maps.fatal", "runtime/panic.go", 1180),
                frame(
                    "github.com/synnaxlabs/x/store.(*Store).Set",
                    "x/store/store.go",
                    20
                ),
            ]
        );
    }

    #[test]
    fn reads_the_last_line_when_the_core_did_not_panic() {
        let stderr = "grpc: an earlier log line\nembedded Driver did not start\n\n";
        let cause = read(stderr).unwrap();
        assert_eq!(cause.message, "embedded Driver did not start");
        assert!(cause.frames.is_empty());
    }

    #[test]
    fn reads_nothing_from_an_empty_stderr() {
        assert_eq!(read("\n  \n"), None);
    }
}
