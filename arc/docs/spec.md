# Arc language specification

Arc is a reactive automation language for hardware control and telemetry systems.
Compiles to WebAssembly for embedded execution in the Synnax platform.

## Comments

```
SingleLineComment ::= '//' [^\n]*
MultiLineComment ::= '/*' .*? '*/'
```

Comments are allowed anywhere in the source code.

## Type system

### Primitive types

```
Type ::= PrimitiveType | ChannelType | SeriesType

PrimitiveType ::= NumericType | 'str' | 'bool'

NumericType ::= IntegerType | FloatType

IntegerType ::= 'i8' | 'i16' | 'i32' | 'i64' | 'u8' | 'u16' | 'u32' | 'u64'

FloatType ::= 'f32' | 'f64'
```

**NumericType defaults**: Integer literals default to `i64`, float literals to `f64`.

### Boolean semantics

Comparisons and logical operators return `bool`. Logical operators (`and`/`or`/`not`)
take `bool` or `series bool` only. No implicit `bool`/numeric conversion; `if` and `=>`
also accept numerics (non-zero is true) and strings (non-empty is true).

```arc
ready := true
in_range := temp > 20.0 and temp < 30.0 // bool
inverted := not ready // false
```

### Channel types

```
ChannelType ::= 'chan' PrimitiveType UnitSuffix?
              | 'chan' SeriesType
```

`chan series T` takes a channel of `T`, and a function reads and writes many samples of
the channel at once through it. A parameter, a variable, and a field of a struct can
have this type. See [Channel series](#channel-series).

### Series types

```
SeriesType ::= 'series' PrimitiveType UnitSuffix?
SeriesLiteral ::= '[' ExpressionList? ']'
```

**Series** are homogeneous arrays with elementwise operations:

```arc
data := [1.0, 2.0, 3.0]
data[0] = 5.0 // element assignment
length := len(data) // i64
first := data[0] // indexing
subset := data[1: 3] // slicing [2.0, 3.0]
scaled := data * 2.0 // [2.0, 4.0, 6.0]
sum := data + [4.0, 5.0, 6.0] // [5.0, 7.0, 9.0]
mask := data > 2.0 // [false, false, true] (series bool)
```

**Rules**:

- An index or slice bound must be an integer type
- A slice bound can be left out: `data[:2]` starts at 0, `data[1:]` runs to the end, and
  `data[:]` copies the whole series
- `data[-1]` is the last element. Out-of-bounds access = runtime error
- Binary ops require equal-length series. When literals fix both lengths, a mismatch is
  a compile error (`E2012`), such as `[1, 2] + [1]` or `[] + [1]`. Any other mismatch,
  such as one with the length of a variable, a slice, or a call, is a runtime error
- Comparisons return `series bool` elementwise
- A `series str` has `+`, `==`, and `!=`, with a series or a `str` on either side. It
  has no other operators
- `and` and `or` apply elementwise to `series bool` operands. A `bool` operand on either
  side applies to each element. When any operand is a series, every operand runs: there
  is no short-circuit
- Empty `[]` without a type takes its element type from its first typed write or use.
  `y[0] = n` with `n i32` gives `series i32`, `y = [true]` gives `series bool`, and
  `not y` gives `series bool`. Number literals and arithmetic keep the element numeric:
  `y += 1` then `y += 1.5` is valid, and an element that nothing else fixes is `f64`. A
  value of another kind after that is an error, such as `y[0] = true` after `y[0] = 1`.
- `w series f64 := y` with an untyped empty `y` is an error. Declare the type on the
  literal: `y series f64 := []`.

### Strings

Strings are immutable UTF-8 sequences supporting:

```arc
msg := "Hello"
greeting := msg + " World" // concatenation
first := msg[0] // indexing
sub := msg[1: 4] // slicing
length := len(msg) // length
equal := msg == "Hello" // equality (returns bool)
```

**Supported operations**: `+` (concatenation), `==`, `!=`, indexing, slicing, `len()`.

**Format strings**: `f"..."` interpolates `{expr}` placeholders. Numeric, string, and
`bool` values are supported. A placeholder that reads a channel takes its latest value
(non-blocking snapshot).

### Numeric literals

```
NumericLiteral ::= IntegerLiteral | FloatLiteral
IntegerLiteral ::= Digit+                        // defaults to i64
FloatLiteral ::= Digit+ '.' Digit* | '.' Digit+  // defaults to f64
```

Examples: `42`, `3.14`, `u8(255)`, `f32(1.5)`

### Boolean literals

```
BooleanLiteral ::= 'true' | 'false'
```

Examples: `armed := true`, `enabled bool := false`

### Zero values

All types have default zero values: integers/floats `0`, `bool` `false`, string `""`,
channels return zero on first read before write.

### Type casting

Explicit casting between primitive types:

```
TypeCast ::= Type '(' Expression ')'
```

**Rules**:

- Widening (e.g., `i16(i8_val)`) is safe (sign/zero extend)
- Narrowing (e.g., `i8(i64_val)`) truncates
- Signed ↔ Unsigned keeps the bits, so `u8(i8(-1))` is `255`
- Float → Integer truncates toward zero, saturates on overflow
- Integer overflow uses two's-complement wrapping. An expression made only of integer
  literals that overflows its type is a compile error (`E2007`).
- `-` on a series of an unsigned type is a compile error (`E2004`). A series has no
  cast, so negate each element as a signed type: `-i16(x[i])`.
- Numeric → `bool` is `x != 0`; `bool` → numeric is `1` or `0`
- Numeric or `bool` → `str` renders text (`"3.14"`, `"true"`); no casts from `str`

## Unit system

Arc supports dimensional analysis with unit annotations on types and literals.

### Unit suffixes on types

Types can have unit suffixes for dimensional tracking:

```arc
velocity f64 m / s := 10.0
distance f64 m := 50.0
duration i64 ns := 1000000000
```

### Unit literals

Numeric literals can have unit suffixes (no whitespace between number and unit). The
suffix is any unit name that a type suffix takes. An unknown suffix, such as `5zzz`,
fails with error E2002.

```
TemporalUnit ::= 'ns' | 'us' | 'ms' | 's' | 'min' | 'h' | 'd'
FrequencyUnit ::= 'hz' | 'khz' | 'mhz' | 'ghz' | 'Hz' | 'kHz' | 'MHz' | 'GHz'
```

Examples: `100ms`, `5s`, `1min` (minute), `1d` (day), `10hz` (= 100ms period), `1khz` (=
1ms period), `50psi`, `10kPa`

**Note**: `min` is minutes; `m` alone is the meter (a length unit). Frequency units
convert to timespan by inverting the period.

### Temporal values

A timespan is an `i64` in the unit of its literal. A timestamp is an `i64` in
nanoseconds:

```arc
import time

duration := 100ms // i64 ms, holds 100
interval := 5s // i64 s, holds 5
timestamp := time.now() // i64 ns
```

### Dimensional compatibility

- **Addition/Subtraction**: Operands must have compatible dimensions
- **Multiplication/Division**: Always valid; two values with units give no unit, and so
  does a number divided by a value with a unit
- **Exponentiation**: The exponent must have no unit, and the result has none

```arc
distance f64 m := 10.0
time f64 s := 2.0
speed := distance / time // f64 with no unit
area := distance ^ 2 // f64 with no unit
```

A number written alone takes the unit of the variable that it is written to. In a sum, a
number with no unit takes the unit of the other operand. As a factor, it has no unit.
The write converts the result one time:

```arc
timeout i64 ms := 5 // holds 5
timeout = 1s * 2 // holds 2000
timeout = 1s + 5 // holds 6000
```

A channel can have a unit too. A read gives a value in that unit. A write converts to
it, as a write to a variable does. When the channel or the value has no unit, a write
takes the number as it is. A `chan` parameter with no unit takes a channel in any unit,
and its values have none in the function.

An integer that converts to a unit in which it does not fit its type wraps, as integer
math does: `s i8 s := a` with `a i8 min` of 3 holds -76, not 180. An operator on two
units uses the values before they wrap, and its arithmetic result wraps: `a > s`
compares 180 with `s`.

A series converts as a number does, element by element, in a write and in a calculation.
The result is a new series:

```arc
delays := [1s, 2s] // series i64 s
limits series i64 ms := delays // [1000, 2000]
limits += delays // [2000, 4000]
late := delays > 1500ms // [false, true]
```

An integer that converts by a factor that is not whole, or to a larger unit, truncates
toward zero with warning `W2002`. An element that does not fit its type wraps, with each
factor, in a write and before an operator uses it. A 64-bit element that converts by a
factor that is not whole stops at the bounds of the type instead. A series of time spans
does not take a rate or a series of rates (`E2008`).

## Variables

A variable names a value. `:=` declares a variable; `$=` declares a stateful variable.
Variables are valid at the top level and inside functions, sequences, and stages. A
top-level variable is immutable: it cannot be reassigned, rebound, or written by a flow,
and cannot be stateful.

```
LocalVariable ::= Identifier ':=' Expression
                | Identifier Type ':=' Expression

StatefulVariable ::= Identifier '$=' Expression
                   | Identifier Type '$=' Expression

BodyVariable ::= Identifier ':=' (SequenceDeclaration | StageDeclaration)

Assignment ::= Identifier '=' Expression
```

A variable's kind is inferred from its initializer:

- **Literal**: a held value (`gain := 6`). Resets to its initial value on each entry
  into its declaring scope. `$=` makes it stateful, keeping its value across entries.
- **Computed**: an expression that reads no channel (`start := time.now()`,
  `gain := 2 * 3`). It runs once on each entry into its declaring scope, at the same
  moment a literal resets, and the variable holds the result. A later `=` replaces the
  value until the next entry. At the top level it runs once when the program starts.
  With `$=` it runs once, on the first entry, and the value persists.
- **Channel read**: a read-only expression over one or more channels
  (`scaled := raw * 2`). It is reactive: when any channel it reads produces new data,
  the variable updates and every flow that reads it re-runs with the new value. A flow
  write is rejected; reassigning with `=` rebinds the expression rather than replacing a
  value.
- **Channel read/write**: a bare channel reference (`c := valve_cmd`). Reads and writes
  the channel; `=` rebinds it to another channel of the same type.
- **Stage or sequence**: the name or a call of a top-level sequence or stage
  (`fill_a := fill(10, valve_a)`). The variable
  [names one copy of it](#members-of-a-stage-or-sequence).

When more than one flow writes a variable in one cycle, the variable takes the write
that runs last and drops the others. Items of a stage in the same stratum run in source
order.

```arc
count := 0 // local
total $= 0 // stateful (persists across invocations)
count = count + 1 // reassignment
```

### Compound assignment

```arc
count += 1 // count = count + 1
value -= 10 // value = value - 10
total *= 2 // total = total * 2
ratio /= 4 // ratio = ratio / 4
remainder %= 3 // remainder = remainder % 3
```

**Rules**: Variables are scoped to the block that declares them (a function, sequence,
stage, or the top level) and are usable only after their declaration. No shadowing of
names in an enclosing scope. Declaration once per scope. Type inference from the
initializer.

## Operators

### Expression grammar and precedence

```
Expression ::= UnaryExpression | BinaryExpression | PrimaryExpression

UnaryOperator ::= '-' | 'not'
BinaryOperator ::= ArithmeticOp | ComparisonOp | LogicalOp
ArithmeticOp ::= '+' | '-' | '*' | '/' | '%' | '^'
ComparisonOp ::= '==' | '!=' | '<' | '>' | '<=' | '>='
LogicalOp ::= 'and' | 'or'
```

**Precedence** (highest to lowest):

1. `^` (right-associative)
2. `-`, `not` (unary, right-associative)
3. `*`, `/`, `%` (left-associative)
4. `+`, `-` (left-associative)
5. `<`, `>`, `<=`, `>=`
6. `==`, `!=`
7. `and` (short-circuit on `bool` operands; with a `series bool` operand, every operand
   runs)
8. `or` (short-circuit on `bool` operands; with a `series bool` operand, every operand
   runs)

`%` takes integers and floats, and its result has the sign of the left operand. A float
`%` by zero is NaN. An integer `%` by zero is a runtime error.

Comparisons do not chain. `1.0 < x < 3.0` and `a == 1 == 5` fail to compile: join each
comparison with `and`, as in `1.0 < x and x < 3.0`.

Examples:

```arc
func example() {
    power := 2 ^ 8 // 256
    neg := -2 ^ 2 // -4: parses as -(2 ^ 2)
    remainder := 10 % 3 // 1
    in_range := temp >= 20 and temp <= 30 // bool
    ready := in_range and not fault
}
```

## Built-in functions

Arc provides the following built-in functions:

- `len(series)` - Returns the length of a series as `i64`
- `len(str)` - Returns the length of a string as `i64`

`time.now()` returns the current timestamp as `i64` with nanosecond time units. The
value is constant within a cycle: every call in one cycle returns the same stamp. It is
a member of the `time` module, so it needs `import time`. A bare `now()` still compiles,
with a deprecation warning.

```arc
import time

data := [1.0, 2.0, 3.0]
length := len(data) // 3 (i64)
msg := "hello"
chars := len(msg) // 5 (i64)
current := time.now() // current timestamp (i64 ns)
```

### Stopping the task

`program.exit(message="", variant="")` stops the task that runs the program. It is a
member of the `program` module, so it needs `import program`. It is a flow sink: it is
valid in a top-level flow, a stage, and a sequence step, but not in a function body.

```arc
import program

burn_done => program.exit(message="Burn complete")
pressure > 900 => program.exit(message="Over pressure", variant="error")

sequence main() {
    stage burn {
        burn_timer => next
    }
    program.exit(message="Sequence complete")
}
```

**Rules**:

- The stop acts like a stop from the Console. The writes of the cycle that calls
  `program.exit` reach readers first, then the task releases control of its channels.
- `message` and `variant` set the final task status. The default is a `success` status
  with the message "Stopped task". `variant` is one of `success`, `info`, `warning`,
  `error`, `loading`, or `disabled`; the compiler rejects any other literal.
- Use `=>` to stop on a truthy value only. `->` stops on every value, `false` and `0`
  included.
- The first `program.exit` of a cycle sets the status. Later calls in the same cycle do
  nothing.
- Calculated channels do not have the `program` module.

## NaN and infinity

A float can hold NaN or infinity. NaN fails every comparison except `!=`, so `x != x` is
true only for NaN. The `math` module has these members. They are not keywords, so a
channel or a variable can use the name `nan` or `inf`.

- `math.is_nan(x)` - Returns `true` if `x` is NaN
- `math.is_infinite(x)` - Returns `true` if `x` is positive or negative infinity
- `math.is_finite(x)` - Returns `true` if `x` is not NaN and not infinite
- `math.nan` - The NaN value
- `math.inf` - The positive infinity value. `-math.inf` is negative infinity

The checks take `f32` or `f64`. A typed integer argument is a compile error. An integer
literal is read as a float. The constants act like a float literal: they fit `f32` or
`f64`, default to `f64`, and do not fit an integer type, so `i32(math.nan)` is a compile
error. In a flow, a constant sends its value: `x -> math.nan -> y`. `x != math.nan` is
always `true`, and `==`, `<`, `>`, `<=`, or `>=` with `math.nan` is always `false`, so
each fails with error E2010: test with `math.is_nan(x)` or `not math.is_nan(x)`.

```arc
import math

sequence main() {
    stage spin_down {
        not math.is_finite(pump_speed) or pump_speed < 15 => next
    }
    stage stopped {
        1 -> pump_stopped
    }
}
```

## Absolute value

`math.abs(x)` returns the absolute value of `x` in the type of `x`. It takes any numeric
type. An unsigned value does not change. The minimum of a signed integer type wraps and
stays negative, so `math.abs` of an `i8` -128 is -128. A series argument is a compile
error. In a flow it takes its value in the parentheses, as in `math.abs(x - y) -> z`.

## Functions

Arc has two execution contexts with different function syntax:

- **Reactive scope** (flow statements): Functions are instantiated as nodes using
  `func(...)` syntax, with an upstream edge feeding the first trigger
- **Imperative scope** (function bodies): Functions are called using `func(args)` syntax

### Function declaration

```
FunctionDeclaration ::= 'func' Identifier '(' InputList? ')' ('{' TriggerList? '}')?
                        OutputType? Block

TriggerList ::= InputList
InputList ::= Input (',' Input)* ','?
Input ::= Identifier (Type ('=' Literal)? | BodyType)
BodyType ::= 'stage' | 'sequence'                      // sequence and stage parameters only

OutputType ::= Type                                    // single unnamed output
             | Identifier Type                         // single named output
             | '(' NamedOutput (',' NamedOutput)* ')'  // multiple named outputs

NamedOutput ::= Identifier Type
```

### Inputs

A function declares a single list of parameters. Each parameter has a name, a type, and
an optional default value (`= literal`, trailing only).

Parameters are written in two bracket groups after the function name. Both contribute to
the same list, in parens-then-braces order:

- The **parens** `()` hold the **inputs**: values set when the function is instantiated
  as a node. The parens are required and may be empty.
- The **braces** `{}` hold the **triggers**: the parameters that upstream edges feed
  (see [Triggers](#triggers)). The braces are optional. A declaration with no braces has
  no triggers.

The last brace block of a declaration is the body. A `{...}` between the parens and
another block is the trigger list: `func f() { ... }` has no triggers, and
`func f() {x f64} { ... }` has one.

```arc
func controller(
    setpoint f64,       // literal-valued: static at instantiation
    sensor chan f64,    // channel-reference: resolved by name
    actuator chan f64,  // channel-reference: resolved by name
) {enable bool} f64 {
// function body
}
```

A `chan` parameter takes a channel: its name, a variable that holds a channel, or a
`chan` parameter of the caller. A number is an error, also the key of a channel.

A function with no inputs has empty parens:

```arc
func add() {x f64, y f64} f64 {
    return x + y
}
```

**Optional parameters** carry a default value and may be omitted (must be trailing):

```arc
func clamp() {value f64, min f64 = 0.0, max f64 = 1.0} f64 {
    if value < min {
        return min
    }
    if value > max {
        return max
    }
    return value
}
```

**Supplying inputs:**

- By name with `=`: `controller(setpoint=100.0)`
- Positionally by declaration order: `filter(50.0)` sets the first input;
  `average(10ms, 100)` sets the first and second. Trailing inputs with defaults may be
  omitted.
- With any expression: `trigger -> f(time.now())` passes the value computed when the
  call fires. A channel name passes the value of the channel at that time, or the
  channel itself to a `chan` input.

### Triggers

In reactive scope, an incoming edge connects to a node. A function's **triggers** name
the parameters that edges feed:

- A single upstream edge feeds the first trigger (`enable` in `controller` above,
  `value` in `clamp`). The upstream value binds to it.
- A function with no triggers has only inputs: the edge activates the node without
  binding a value. `func f(x f64) { }` declares an input `x`, not a trigger.
- A call that starts a flow and gives every input and then every trigger a value by
  position, such as `median3(a, b, c) -> out`, is an expression that reads its
  arguments.

### Calling functions (imperative scope)

Inside function bodies, call other functions using parentheses:

```arc
func process() {x f64} f64 {
    clamped := clamp(x, 0.0, 100.0) // function call
    return clamped * 2.0
}
```

### Instantiating functions (reactive scope)

In flow statements, instantiate functions as nodes with parens after the name. The paren
must touch the name:

```arc
sensor -> controller(setpoint=100.0, sensor=temp, actuator=valve)
```

The upstream edge feeds the function's first trigger.

### Multi-output functions

Functions can have multiple named outputs:

```arc
func threshold() {value f64} (above f64, below f64) {
    if value > 50.0 {
        above = value
    } else {
        below = value
    }
}
```

### Stateful variables

Functions can declare **stateful variables** using `$=` that persist across invocations.
They reset each time the stage, sequence, or step that calls the function starts:

```arc
func counter() i64 {
    count $= 0 // persists across calls
    count = count + 1
    return count
}
```

### Channel operations in functions

Functions can read from and write to channels:

```arc
func controller(input chan f64, output chan f64, threshold f64) {
    value := input // read from channel (non-blocking)
    if value > threshold {
        output = value // write to channel
    }
}
```

Functions can also reference global channels directly by name.

#### Channel series

A `chan series T` parameter takes a channel whose data type is `T`. `T` is any number
type, `bool`, or `str`, with or without a unit.

```arc
func double(input chan series f64, output chan series f64) {
    output = input * 2.0
}

time.interval(100ms) -> double(sensor, doubled)
```

**Read**: a read gives, as a `series T` in the order they came, each sample that came
since the last run of this function node that read the channel. It is empty when there
is none.

- Each function node has its own position in each channel, so two functions that read
  one channel both get every sample.
- The first run gets the samples that came in the cycle of that run, and none from
  before it.
- Every read in one run gives the same samples. A run that does not read the channel
  leaves the samples for the next run.
- A function that reads a `chan series T`, by itself or through a function that it
  calls, runs once for each batch of its triggers, not once for each sample. A batch is
  the samples that came in one cycle. Each trigger gives its last sample, also a trigger
  with no new sample, so batches of two triggers in one cycle give one run. The last
  sample of a trigger that takes a series is one whole series. An output gets one value,
  with the latest timestamp of those last samples. An expression that starts a flow,
  such as `both(a, b) -> out`, has the time of its run.
- When the stage or the sequence of the function stops, the function forgets its
  position. The next time it starts, its first run is a first run again.
- A run reads the samples that came in, as a read of a `chan T` does. A write in the
  same cycle does not change them.
- A change of the data type of the channel converts the samples. A sample that does not
  convert ends the run with an error, and the next run reads the samples after it.

The program holds the samples for the slowest function: at most 1,024 series of one
channel, and 16 MiB for the program. Here a series is the samples of one write to the
channel, and a batch can hold several. Past the first limit the program drops the oldest
series of that channel. Past the second it drops the oldest series of the channel that
holds the most bytes. Each channel that loses samples gives the warning
`Skipped samples of a channel` once. The newest series of a channel always stays.

**Write**: a write of a `series T` writes each of its samples, as repeated writes of the
samples to a `chan T` do. Their timestamps are 1 ns apart, and all of them come after
the last timestamp that the program wrote to the channel. An empty series writes
nothing.

**Restrictions**: the element type and the unit of the channel must match. A
`chan series T` parameter can go to a `chan series T` or a `series T` parameter, but not
to a `chan T` parameter. A stage or a sequence can have a `chan series T` parameter, but
it can only pass it to a function: a flow cannot use it. A variable and a field of a
struct can also have the type `chan series T`, with the same rules.

`time.of(channel)` gives the timestamp of the sample that a read of `channel` gives in
the same call: the stamp that the sample was written with, or its arrival stamp for a
virtual channel. It gives 0 when the channel has no sample, or when the stamp of the
sample has not arrived yet. The argument must name a channel: a local variable is a type
error. The arrival is the moment the program takes the sample in, however much later a
function reads it. As a flow statement, `time.of(channel) -> out` sends the timestamps
of each new series of the channel. It skips a series that does not convert to the data
type of the channel, and reports the error.

```arc
import time

func stamp() {
    if pressure > 2.0 {
        alarm_at = time.of(pressure) // the stamp of the value that the if read
    }
}
time.of(pressure) -> pressure_stamps
```

**Restrictions**: No closures, no nested functions. Recursion is allowed.

## Control flow

```
IfStatement ::= 'if' Expression Block ElseIfClause* ElseClause?
ElseIfClause ::= 'else' 'if' Expression Block
ElseClause ::= 'else' Block
ForStatement ::= 'for' ForClause? Block
ForClause ::= Identifier (',' Identifier)? ':=' Expression | Expression
```

`for` iterates a series or `range()`, tests a condition, or is empty to loop forever.
Typed `range()` arguments must share one integer type, which types the loop variable.
Untyped literals adopt it. All literals give `i64`.

```arc
if pressure > 100 {
    alarm = true
} else if pressure > 80 {
    warning = true
} else {
    alarm = false
}
```

### Return statements

```arc
func example() f64 {
    if done {
        return 0.0 // early return with value
    }
    return compute() // explicit return required
}

func sideEffect() {
    if skip {
        return // early exit (no value for void functions)
    }
    // more work
}
```

Explicit `return` statements are required for functions with return types. No implicit
returns.

## Flow layer

The flow layer connects functions via channels in the reactive scope.

### Flow statement grammar

```
FlowStatement ::= FlowNode (FlowOperator (RoutingTable | FlowNode))+

FlowOperator ::= '->'       // continuous flow
               | '=>'       // conditional flow

RoutingTable ::= '{' RoutingEntry (',' RoutingEntry)* '}'

RoutingEntry ::= RoutingKey ':' FlowNode (('->' | '=>') FlowNode)*

RoutingKey ::= Identifier | 'true' | 'false'

FlowNode ::= Identifier           // channel, variable, stage, or sequence name
           | FunctionInvocation MemberPath?   // func(...), sequence(...), or stage(...)
           | Expression           // inline computation
           | StageDeclaration     // with no name, runs in place
           | SequenceDeclaration  // with no name, runs in place
           | 'next'               // ends its stage

MemberPath ::= ('.' Identifier)+
```

An output routing entry's case body is a sink, a full flow statement, or a stage or
sequence with no name. The routed output feeds a sink or a func at the head of a flow,
and starts a stage, sequence, or `next` only on a true value. Otherwise it only runs the
entry.

### Simple pipelines

```arc
sensor -> filter(threshold=50.0) -> controller() -> actuator
```

### Output routing tables

Branch on named outputs; the output that fires runs its entry:

```arc
sensor -> demux() -> {
    high: alarm,
    low: all_clear
}
```

### Expressions in flows

Inline expressions act as implicit functions. Expressions can reference identifiers in
scope (channels, variables), literals, and function calls, but not function-local
variables.

```arc
temperature > 100 -> alarm() // comparison (the edge carries a bool)
 (sensor1 + sensor2) / 2.0 -> display // arithmetic
pressure > 100 or emergency -> shutdown() // logical (emergency is a chan bool)
```

### Selecting on a boolean

`select()` runs the `true` or `false` entry for each `bool` trigger. Each output is `u8`
and emits `1`.

```arc
pressure > 500.0 -> select() -> {
    true: alarm,
    false: all_clear
}
```

### Series in flows

An edge can carry a series of any element type. Each value of the edge is one whole
series, so a func whose trigger input is a series runs one time for each value:

```arc
func window() {v f64} series f64 {
    last series f64 $= [0.0, 0.0, 0.0]
    last[0] = last[1]
    last[1] = last[2]
    last[2] = v
    return last
}

func peak() {s series f64} f64 {
    top := s[0]
    for v := s {
        if v > top {
            top = v
        }
    }
    return top
}

sensor -> window() -> peak() -> highest
```

- A func that also reads a `chan series T` runs once for each batch, and gets the last
  series of the batch. See [channel series](#channel-series).
- The element type and its unit must match the input. A func that takes one value does
  not run for each element: `window() -> scale()` with `scale() {v f64}` is an error.
- An empty series is a value. The func runs and gets `[]`.
- An expression in a flow runs one time in each cycle, on the newest value of each
  channel, for a series as for one value. So `sensor * [1.0, 2.0] -> f()` gives one
  series for a cycle that brings many samples.
- Each reader has its own series. A write to an element does not change what another
  reader gets.
- A channel takes a series of its value type and gets each element, 1 ns apart. The
  times start at the time of the cycle, or 1 ns after the last write to the channel. Two
  channels can get a different number of elements, since each has its own times. An
  empty series writes nothing, and a step that ends with the write still completes.
- A series is not a condition. It cannot trigger `=>`, and a step of a sequence cannot
  end with it.
- The series that a func gives in one cycle can pass those that it takes by at most 64
  MiB.

### Cycle detection

Flow graphs must be acyclic within each scope:

- **Top-level flows** (`->`): Must be acyclic
- **Flows within a stage** (`->`): Must be acyclic
- **Stage transitions** (`=>`): Can be cyclic (valid state machines)

### Sequence and stage parameters

A named top-level sequence or stage can declare parameters, with the syntax of function
[inputs](#inputs). A parameter can also have the type `stage` or `sequence`. A member of
a sequence or stage cannot declare parameters. It reads the parameters of the top-level
scope that holds it.

```arc
sequence fill(limit f32, valve chan bool) {
    stage open {
        true -> valve
        tank > limit => next
    }
    stage close {
        false -> valve
    }
}

stage vent(valve chan bool) {
    true -> valve
}

start_a => fill(10, valve_a)
start_b => fill(limit=20, valve=valve_b)
abort => vent(vent_valve)
```

Each call is its own instance with its own state, and instances run at the same time. A
named top-level sequence or stage has a parameter list in its declaration and
parentheses in each call. The list can be empty.

- Arguments are all positional or all named. Trailing parameters with defaults may be
  omitted.
- A `chan` parameter takes a channel, a top-level variable that holds a channel, or a
  `chan` parameter of the caller.
- A value parameter takes a literal, or a variable or an expression that reads no
  channel. The parameter takes the value of its argument when its sequence or stage
  starts.
- A value parameter cannot be reassigned. A `chan` parameter can be read and written,
  but a variable cannot alias it.
- A sequence or stage cannot hold a copy of itself, directly or through other sequences
  or stages.
- A `stage` or `sequence` parameter takes a variable that
  [names a copy](#members-of-a-stage-or-sequence), a `stage` or `sequence` parameter of
  the caller, or a call such as `hotfire()`, whose new copy the callee owns. A call in a
  sequence can also pass a step of that sequence. A line that names the parameter acts
  on the argument.
- A variable can alias a `stage` or `sequence` parameter, such as `t := target`.

## Structs

A struct is a named group of fields. It gives a function, a stage, or a sequence the
channels and the values of one system as one argument. A struct exists only at compile
time, so the compiled program holds only its fields.

```
StructDeclaration ::= 'export'? 'struct' Identifier
                      '{' StructField (',' StructField)* ','? '}'
StructField       ::= Identifier Type
StructValue       ::= Identifier ('.' Identifier)?
                      '{' FieldValue (',' FieldValue)* ','? '}'
FieldValue        ::= Identifier '=' Expression
```

```arc
struct tank {
    pt    chan f32,
    vlv   chan bool,
    limit f32,
}

tank_a := tank{pt = a_pt, vlv = a_vlv, limit = 300}

func shut(t tank) {
    t.vlv = false
}

sequence fill(t tank) {
    stage open {
        true -> t.vlv
        t.pt > t.limit => next
    }
    stage done {
        shut(t)
    }
}

a_run := fill(tank_a)
b_run := fill(tank{pt = b_pt, vlv = b_vlv, limit = 400})

start_a => a_run
start_b => b_run
```

- A struct declaration and a struct variable are valid only at the top level, and a
  struct variable cannot be reassigned.
- A field has a channel type or a value type, and it has no default. A `chan` field can
  be read and written. A value field can only be read, and in a struct variable its
  value is a constant.
- A struct value gives each field one time, by name, and its `{` touches the struct
  name. It is the whole value of a top-level variable or the argument for a struct
  parameter.
- A function, a stage, and a sequence can take a struct parameter, such as `t tank` or
  `t lib.tank`. A struct is not a return value, a stateful variable, or a value in a
  flow.

## Sequences

Sequences extend Arc's reactive model to support sequential automation workflows like
test sequences, state machines, and ordered procedures.

### Core concepts

**Sequence**: An ordered list of steps: flow statements, stages, and nested sequences.
Only one step is active at a time.

**Stage**: A state within a sequence. When active, its reactive flows execute; when
inactive, they don't.

**Two edge types**:

- `->` (Continuous): Reactive flow that runs while the stage is active
- `=>` (Conditional): Propagates only when the source output is truthy (a `bool` `true`,
  a non-zero numeric, or a non-empty string)

### Sequence syntax

```
SequenceDeclaration ::= 'sequence' Identifier? Parameters? Body

StageDeclaration ::= 'stage' Identifier? Parameters? Body

Parameters ::= '(' InputList? ')'

Body ::= '{' BodyItem* '}'

BodyItem ::= FlowStatement | Assignment | SingleInvocation
           | VariableDeclaration | StageDeclaration | SequenceDeclaration
```

### Example

```arc
sequence main() {
    stage pressurize {
        // Reactive flows: run continuously while stage is active
        sensor -> pressure_control(target=500.0)
        // One-shot transitions: fire once when condition is true
        pressure > 500.0 => next
        abort_btn => abort
    }

    stage ignite {
        igniter_cmd = true
        flame_detected => next
    }

    stage complete {
        igniter_cmd = false
        true => next // completes main
    }

    stage abort {
        all_valves_cmd = false
    }
}
```

### Definition order and `next`

The `next` keyword resolves to the next step in definition order. In the last step of a
sequence, it completes the sequence (see [Step completion](#step-completion)):

```arc
sequence main() {
    stage step1 {
        true => next
    } // next = step2
    stage step2 {
        true => next
    } // next = step3
    stage step3 {
        done => next
    } // completes the sequence
}
```

**Rules**:

- `next` is only valid within a stage or a sequence (not in top-level flow statements)
- `next` ends the stage that holds it. If the stage is a step, its sequence advances. In
  the last step, it completes the sequence

### Transition targets

- `=> next` — End this stage and go to the next stage in definition order
- `=> name` — Go to a [member](#members-of-a-stage-or-sequence) of the stage or sequence
  that holds the line
- `=> name.stage_name` — Go to a stage of a member that is a sequence
- `=> name(...)` — Run a new copy of a top-level stage or sequence inside the holder
- `=> stage { ... }` — Run a stage or sequence with no name inside the holder

### Step completion

A sequence runs its steps in order. When a step completes, the sequence advances; when
its last step completes, the sequence exits. A completed top-level sequence goes idle:
the task keeps running, and the trigger of the sequence can start it again.

A nested sequence is one step of its parent: when it completes, the parent advances or
exits in turn. A sequence declared inside a stage does not advance anything when it
completes. The stage leaves only through its own transition.

A flow step completes when it writes any value to a channel or variable, when its final
node emits a truthy output, or when that node runs without error and has no outputs. A
stage completes only on `next`. It also leaves through an explicit `=>` transition to a
stage. Writes that the stage makes in the cycle it completes reach their channels.

### Reactive vs one-shot semantics

**Reactive flows (`->`)**: Execute every time the source produces a value while the
stage is active. A `->` in front of a stage, a sequence, or `next` is an error.

**Conditional transitions (`=>`)**: Propagate only when the condition is truthy (a
`bool` `true`, a non-zero numeric, or a non-empty string). A transition to a running
stage or sequence does not restart it. A transition to the stage or sequence that holds
it leaves and re-enters it.

**Entry nodes**: Fire once per scope activation, and again on re-entry. A node is an
entry node when nothing flows into it and it reads no channels: a literal, or a call
taking only `(...)` inputs.

### Scope entry semantics

When entering a stage or a sequence:

1. Local variables (`:=`) reset to their initial values. Stateful variables (`$=`) of
   the stage or sequence keep their state, and the `$=` of each function that the scope
   calls resets. The `$=` of a function that a step calls also resets each time that
   step starts.
2. Reactive flows start fresh; a sequence restarts at its first step

Aside from the stateful variables (`$=`) of stages and sequences, a scope keeps no
memory between entries.

When a scope stops, every stage and sequence inside it stops too. A body that a trigger
starts inside a stage runs again after the stage re-enters only when that trigger fires
again.

### Members of a stage or sequence

A stage or sequence owns its members. A member is a stage or sequence that it declares,
a `:=` variable that names one copy of a top-level sequence or stage (such as
`fill_a := fill(10, valve_a)`), or a `stage` or `sequence` parameter. A stage cannot
declare such a variable. A member stops when its owner stops.

- A go to (`=>`) names a member of a sequence that holds the line, or a parameter. The
  sequence moves to that member, and the stage that holds the line ends, as on `next`.
- A call alone on a line runs there, as a step of a sequence or for as long as its stage
  runs. In a sequence, the declaration of a variable is a step, and its copy runs at
  that line.
- A variable can be an argument of a member that is declared after it. Both use the one
  copy.
- A line outside can go to a member by name, such as `abort_cmd => hotfire_a.abort` or
  `skip_cmd => hotfire_a.chill.close`. Each sequence on the path moves to the named
  step, and one that is already there does not start again. A member inside a stage has
  no name outside that stage.

Within one sequence, only the first true transition in source order acts.

A variable can also declare its sequence or stage, such as `main := sequence { ... }`.
That sequence or stage has no name and no parameter list, and the variable names its one
copy. A function cannot declare one.

At the top level, a member path after a call, such as `=> fill(10, valve_a).close`,
starts a new copy at that member. Each line has its own copy. The path can name only the
steps of a sequence, at any depth.

### Top-level entry points

Entry points connect external events to sequences:

```arc
start_cmd => main() // channel triggers sequence
emergency_stop => abort() // multiple entries allowed, each starts its own copy
```

With `=>`, the sequence starts when the source produces a truthy value. A line that
calls a top-level stage or sequence has its own copy of it, and a line that names a
variable uses the one copy of the variable. A `->` in front of a stage or sequence is an
error.

## Naming and scoping

**Global namespace**: All functions, sequences, and external channels must have unique
names.

**Variable scoping**: Variables are function-scoped. Cannot shadow global names.

**Channel declaration**: Channels are external to Arc, referenced by path.

```
ChannelPath ::= Identifier ('.' Identifier)* | "'" PathCharacter+ "'"
PathCharacter ::= [^'\\\r\n] | "\'" | '\\' | '\n' | '\r'
```

A path joins the folder names and the channel name with dots. A path in single quotes,
such as `'Stand A.pt-01'`, holds any name, always names a channel, and works at each
place that takes a channel: a flow node, an expression, an assignment target, a call
argument, an authority entry, and a format string placeholder. A path with no quotes
that is also a member of an imported module does not compile.

## Language restrictions

These simplify implementation while maintaining expressiveness:

1. **No mixed-type arithmetic**: Explicit casts required (`f32(x) + y`)
2. **No dynamic function instantiation**: Functions are instantiated as nodes at compile
   time
3. **No assignment in expressions**: Separate statements required
4. **No partial function application**: Must provide all required arguments
5. **No closures**: Functions cannot capture variables from enclosing scope
6. **No nested functions**: Functions cannot be defined inside other functions
7. **No space before `(`**: The `(` of a call or of a function, stage, or sequence
   declaration must touch the name before it

## Error handling

### Compile-time errors

- **Type errors**: Mismatches, invalid casts
- **Name resolution**: Undefined identifiers, duplicates, shadowing
- **Structural**: Missing returns, unreachable code, wrong argument count
- **Flow graph**: Cycles in non-transition flows, unconnected triggers, type mismatches
- **Dimensional**: Unknown unit names (`E2002`), incompatible units in operations, an
  exponent with a unit
- **Operands**: Non-`bool` logical operands, series literals of different lengths
  (`E2012`)
- **Constants**: An expression made only of integer literals that overflows its type
  (`E2007`), such as `x i8 := 100 + 100`, or that divides or takes a modulo by zero
  (`E2000`), such as `x := 1 / 0`. A negated literal is one signed value, so
  `x i8 := -128` fits. A cast passes a constant through only when the target type holds
  it. Each element of a series literal follows the same rules, so
  `s series i8 := [100] + 100` is an error. Float arithmetic follows IEEE 754 and is
  never a constant error.

### Runtime errors

- **Arithmetic**: Integer division/modulo by a zero that is not constant
- **Array/String**: Out-of-bounds access, length mismatch in series operations that
  literals do not show
- **Channel**: Type mismatches (if not statically verified)

A runtime error traps the node. The runtime reports the error and ends that node's
cycle: the node emits no samples and marks no output changed, so nodes downstream of it
do not run. That includes a call that takes the result of the node as an argument: it
does not run on an earlier value. A node processing a series discards the samples before
the trap along with the rest, so output never depends on where in the series the trap
occurred. Stateful variables keep what the body wrote before the trap, and the node runs
again from that state on the next cycle.

## Compilation target

Arc compiles exclusively to WebAssembly (WASM).

### Compilation output

The compiler produces a package containing:

1. **IR (Intermediate Representation)**:
   - Functions: declared function signatures and metadata
   - Nodes: instantiated function instances with input values
   - Edges: dataflow connections between nodes
   - Strata: topological execution ordering
   - Sequences: state machine definitions with stages

2. **WASM Module**: Compiled bytecode for function bodies

3. **Output Maps**: Memory layout information for multi-output functions

### WASM module structure

Generated module contains:

- **Imports**: Host functions for channel ops, series ops, state persistence, builtins
- **Exports**: One exported WASM function per Arc function
- **Memory**: Optional linear memory for multi-output functions (1 page = 64 kB)

Example imports:

```wasm
"env"."channel_read_f64": [i32] -> [f64]
"env"."channel_write_i32": [i32, i32] -> []
"env"."channel_read_series_f64": [i32] -> [i32]
"env"."channel_write_series_f64": [i32, i32] -> []
"env"."series_len": [i32] -> [i64]
"env"."state_load_f64": [i32, i32] -> [f64]
"env"."channel_read_bool": [i32] -> [i32]
"env"."now": [] -> [i64]
```

**Type mapping**: `i8`-`i32`, `u8`-`u32`, `bool` → WASM `i32` (`bool` is `0`/`1`);
`i64`, `u64` → WASM `i64`; `f32` → WASM `f32`; `f64` → WASM `f64`.

### Stratified execution

The runtime executes nodes in stratified order for deterministic reactive scheduling:

1. **Global strata**: Nodes not in any sequence execute first
2. **Stage strata**: Active stage nodes execute in topological order
3. **Convergence**: Stage transitions trigger re-evaluation until stable

### Compilation pipeline

```
Source Code
    ↓
Parser (ANTLR4) → AST
    ↓
Analyzer Pass 1: Collect declarations → Symbol table
    ↓
Analyzer Pass 2: Type checking + Validation
    ↓
Analyzer Pass 3: Constraint unification (if type variables)
    ↓
Stratifier: Compute execution order
    ↓
Compiler: Generate WASM + Build IR
    ↓
Output Package (IR + WASM + Maps)
```

### Runtime responsibilities

The Synnax runtime handles:

- Reactive scheduling with event queue
- Channel management (unbounded FIFO queues)
- Function lifecycle and state persistence
- Memory management for WASM modules
- Flow graph execution in stratified order
- Snapshot semantics for non-blocking reads
