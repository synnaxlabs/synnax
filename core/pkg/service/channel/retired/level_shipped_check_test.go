// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired_test

import (
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// shippedLevels are the programs with levels that v0.62.1 shipped, in the form that the
// earlier steps of the upgrade give them, with the data channels that share a time
// channel. The release notes name a function and a limit that they do not give.
var shippedLevels = []struct {
	name, text string
	written    []string
}{
	{
		name:    "the entries of the reference",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `authority (
    200
    press_vlv_cmd 100
    vent_vlv_cmd 150
)

1 -> press_vlv_cmd
0 -> vent_vlv_cmd
`,
	},
	{
		name:    "the fill sequence of the reference",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import control

authority 100

sequence fill() {
    stage pressurize {
        control.set_authority(value=220, channel=press_vlv_cmd)
        1 -> press_vlv_cmd
        tank_pt > 300 => next
    }
    stage hold {
        control.set_authority(value=100)
        0 -> press_vlv_cmd
    }
}

start_cmd == 1 => fill()
`,
	},
	{
		name:    "the abort of the release notes of 0.51",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd", "output"},
		text: `// default 200, with per-channel overrides for press_vlv_cmd and vent_vlv_cmd
authority (
    200
    press_vlv_cmd 100
    vent_vlv_cmd 150
)

func filter() {v f32} f32 {
    return v
}

sequence main() {
    stage monitor {
        sensor -> filter() -> output
        sensor > 300 => abort
    }
    stage abort {
        // escalate at runtime to override all other writers
        set_authority(value=255)
        0 -> press_vlv_cmd
        1 -> vent_vlv_cmd
    }
}

start_cmd => main()
`,
	},
	{
		name:    "the sample sequence of the Console",
		written: []string{"sample_press_vlv_cmd", "sample_vent_vlv_cmd"},
		text: `import control
import time

// The sequence outranks the schematic, so a Start click does not take the valves. An
// operator takes a valve with its control chip.
authority 100

sequence press() {
    stage idle {
        0 -> sample_press_vlv_cmd
        0 -> sample_vent_vlv_cmd
        sample_start_cmd == 1 => pressurize
    }
    stage pressurize {
        control.set_authority(value=100)
        1 -> sample_press_vlv_cmd
        0 -> sample_vent_vlv_cmd
        sample_tank_pt > 450 => abort
        sample_abort_cmd == 1 => abort
        sample_tank_pt > 300 => hold
    }
    stage hold {
        0 -> sample_press_vlv_cmd
        sample_abort_cmd == 1 => abort
        time.wait(duration=10s) => vent
    }
    stage vent {
        1 -> sample_vent_vlv_cmd
        sample_tank_pt < 5 => idle
    }
    // Abort raises the sequence to the authority of a control chip, so its commands
    // reach a valve an operator holds.
    stage abort {
        control.set_authority(value=255)
        0 -> sample_press_vlv_cmd
        1 -> sample_vent_vlv_cmd
        sample_start_cmd == 1 => pressurize
    }
}

true => press()
`,
	},
	{
		name:    "the low priority sequence",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import time
authority 100

start_low_cmd => main()

sequence main() {
    stage active {
        0 -> press_vlv_cmd
        time.wait(100ms) => active
    }
}
`,
	},
	{
		name:    "the high priority sequence",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import control
import time
authority 200

start_high_cmd => main()

sequence main() {
    stage active {
        1 -> press_vlv_cmd
        time.wait(100ms) => active_hold
    }
    stage active_hold {
        1 -> press_vlv_cmd
        time.wait(5s) => done
    }
    stage done {
        control.set_authority(0)
    }
}
`,
	},
	{
		name:    "the emergency sequence",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import control
authority 100

start_seq_cmd => main()

sequence main() {
    stage normal {
        1 -> press_vlv_cmd
        press_pt > 50 => emergency
    }
    stage emergency {
       control.set_authority(255)
        0 -> press_vlv_cmd
        1 -> vent_vlv_cmd
        press_pt < 5 => safed
    }
    stage safed {
        0 -> press_vlv_cmd
        0 -> vent_vlv_cmd
    }
}
`,
	},
	{
		name:    "the Python override",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `authority 200

start_seq_cmd => main()

sequence main() {
    stage pressurize {
        1 -> press_vlv_cmd
        wait(100ms) => pressurize
    }
}
`,
	},
	{
		name:    "the schematic override",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import control

authority 0

start_seq_cmd => main()

sequence main() {
    stage pressurize {
        control.set_authority(value=210, channel=press_vlv_cmd)
        1 -> press_vlv_cmd
        seq_close_cmd => depressurize
        wait(100ms) => pressurize
    }
    stage depressurize {
        control.set_authority(value=210, channel=press_vlv_cmd)
        0 -> press_vlv_cmd
        wait(100ms) => depressurize
    }
}
`,
	},
	{
		name:    "the bang-bang controller",
		written: []string{"press_vlv_cmd", "vent_vlv_cmd"},
		text: `import control
authority (
    press_vlv_cmd 210
    vent_vlv_cmd 210
)

func high_bang(
    sensor chan f32,
    set_point f32,
    lower_deadband f32,
    upper_deadband f32,
    abort_threshold f32,
) u8 {
    state u8 $= 0
    if sensor > (set_point + upper_deadband) {
        state = 0
    } else if sensor < (set_point - lower_deadband) {
        state = 1
    }
    if sensor > abort_threshold {
        state = 0
    }
    return state
}

func low_bang(
    sensor chan f32,
    set_point f32,
    lower_deadband f32,
    upper_deadband f32,
    abort_threshold f32,
) u8 {
    state u8 $= 0
    if sensor < (set_point - lower_deadband) {
        state = 1
    } else if sensor > (set_point + upper_deadband) {
        state = 0
    }
    if sensor > abort_threshold {
        state = 0
    }
    return state
}

sequence bang_bang_controller() {
    stage start {
        set_authority(value=220, channel=press_vlv_cmd)
        control.set_authority(value=220, channel=vent_vlv_cmd)
        interval(200ms) -> high_bang(
            sensor=press_pt,
            set_point=50,
            lower_deadband=5,
            upper_deadband=5,
            abort_threshold=100
        ) -> press_vlv_cmd
        interval(200ms) -> low_bang(
            sensor=press_pt,
            set_point=10,
            lower_deadband=5,
            upper_deadband=5,
            abort_threshold=100
        ) -> vent_vlv_cmd
        bb_stop_cmd => stop
    }
    stage stop {
        0 -> press_vlv_cmd
        0 -> vent_vlv_cmd
        wait(250ms) => yield
    }
    stage yield {
        control.set_authority(value=0, channel=press_vlv_cmd)
        set_authority(value=0, channel=vent_vlv_cmd)
        bb_start_cmd => start
    }
}

bb_start_cmd => bang_bang_controller()
`,
	},
	{
		name:    "the abort sequence of the client",
		written: []string{"ox_mpv_cmd", "ox_vent_cmd", "ox_tpc_cmd"},
		text: `authority 0

start_sim_cmd => main()


sequence main() {
    stage listen {
        ox_pt_1 > 200 and ox_pt_2 > 200 => next
        ox_tc_1 -> stable_for(duration=1s) => next
    }
    stage abort {
        set_authority(value=255)
        0 -> ox_mpv_cmd
        1 -> ox_vent_cmd
        0 -> ox_tpc_cmd
        wait(duration=50s) => next
    }
    stage safe {
        set_authority(value=0)
    }
}
`,
	},
}

// shippedCluster returns a cluster where one time channel times all of written, or each
// has its own, with the channels that the programs read.
func shippedCluster(
	written []string,
	shared bool,
) (c levelCluster, reads []channel.Key) {
	key := channel.Key(200)
	add := func(name string, t types.Type) channel.Key {
		key++
		c.after = c.after.With(channelSymbol(name, key, t))
		return key
	}
	var clock levelClock
	for i, name := range written {
		t := types.U8()
		if name == "output" {
			t = types.F32()
		}
		if i == 0 || !shared {
			clock = levelClock{key: channel.Key(300 + i)}
			c.clocks = append(c.clocks, clock)
		}
		last := &c.clocks[len(c.clocks)-1]
		last.users = append(last.users, retired.User{Key: add(name, t), Path: name})
	}
	for _, name := range []string{
		"start_cmd", "start_low_cmd", "start_high_cmd", "start_seq_cmd",
		"start_sim_cmd", "seq_close_cmd", "bb_start_cmd", "bb_stop_cmd",
		"sample_start_cmd", "sample_abort_cmd",
	} {
		reads = append(reads, add(name, types.U8()))
	}
	for _, name := range []string{
		"tank_pt", "press_pt", "sensor", "sample_tank_pt",
		"ox_pt_1", "ox_pt_2", "ox_tc_1",
	} {
		reads = append(reads, add(name, types.F32()))
	}
	c.before = c.after
	for i, clock := range c.clocks {
		c.before = c.before.With(channelSymbol(
			written[i]+"_time", clock.key, types.TimeStamp(),
		))
	}
	return c, reads
}

var _ = Describe("Check: the levels of the programs that v0.62.1 shipped", func() {
	entries := make([]TableEntry, 0, 2*len(shippedLevels))
	for i, p := range shippedLevels {
		entries = append(entries,
			Entry(p.name+", one time channel", i, true),
			Entry(p.name+", one time channel for each", i, false),
		)
	}
	DescribeTable("Should convert with no stop and keep each level",
		func(ctx SpecContext, i int, shared bool) {
			const orders, cycles = 40, 40
			var (
				shipped  = shippedLevels[i]
				c, reads = shippedCluster(shipped.written, shared)
				res      = convertLevels(ctx, shipped.text, c)
				after    = res.Program.Sources[0].Text
				random   = rand.New(rand.NewPCG(uint64(i), 1))
				acted    = make(set.Set[string])
				setters  set.Set[string]
			)
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Limits).To(BeEmpty())
			inputs := func() map[channel.Key]float64 {
				GinkgoHelper()
				in := make(map[channel.Key]float64)
				for _, key := range reads {
					if random.IntN(3) == 0 {
						continue
					}
					sym := MustSucceed(c.after.ResolveKey(ctx, uint32(key)))
					if strings.HasSuffix(sym.Name, "_cmd") {
						in[key] = float64(random.IntN(2))
					} else {
						in[key] = []float64{0, 3, 12, 60, 110, 250, 350, 500}[random.IntN(8)]
					}
				}
				return in
			}
			for range orders {
				p := openLevelPair(ctx, c, shipped.text, after)
				d := p.compare(ctx, inputs, cycles)
				Expect(d.String()).To(BeEmpty(), after)
				Expect(d.met).To(BeFalse())
				acted.Add(p.old.acted.Slice()...)
				setters = p.old.setters
			}
			Expect(acted).To(Equal(setters), "a call never acted")
		},
		entries,
	)
})
