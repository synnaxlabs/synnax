package writer_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ZZ debug", func() {
	It("three groups, one lost, end", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		x, y, z := db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		all := []cesium.ChannelKey{x, y, z}
		show := func(at string) {
			for _, k := range all {
				fmt.Println(at, k, db.values(ctx, telem.TimeRangeMax, k), db.stamps(ctx, k))
			}
		}
		live := MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "live", Name: "live"}, Channels: all,
			TimeGroups: [][]cesium.ChannelKey{{x}, {y}, {z}},
			Start:      10 * telem.SecondTS, Authorities: []control.Authority{1},
		}))
		MustSucceed(live.Write(ctx, live.frame(all, 10)))
		fmt.Println(live.Commit(ctx))
		show("after commit")
		hi := MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "hi", Name: "hi"}, Channels: []cesium.ChannelKey{x},
			Start: 10 * telem.SecondTS, Authorities: []control.Authority{2},
		}))
		show("after hi")
		fmt.Println(live.EndDomain(ctx, live.clock(x), live.clock(y), live.clock(z)))
		show("after end")
		fmt.Println(hi.Close())
		MustSucceed(live.Write(ctx, live.frame(all, 20)))
		fmt.Println(live.Commit(ctx))
		show("after 20")
		fmt.Println(live.Close())
		show("end")
	})
	It("two groups, one taken", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		x, y := db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		all := []cesium.ChannelKey{x, y}
		show := func(at string) {
			for _, k := range all {
				fmt.Println(at, k, db.values(ctx, telem.TimeRangeMax, k), db.stamps(ctx, k))
			}
		}
		cfg := storageConfig{
			ControlSubject: control.Subject{Key: "a", Name: "a"}, Channels: all,
			TimeGroups: [][]cesium.ChannelKey{{x}, {y}},
			Start:      10 * telem.SecondTS, Authorities: []control.Authority{100},
		}
		a := MustSucceed(db.OpenWriter(ctx, cfg))
		MustSucceed(a.Write(ctx, a.frame(all, 10, 11)))
		cfg.ControlSubject = control.Subject{Key: "b", Name: "b"}
		cfg.Authorities = []control.Authority{50, 200}
		b := MustSucceed(db.OpenWriter(ctx, cfg))
		fmt.Println("clocks", a.w.Clocks, b.w.Clocks)
		_, err := b.Write(ctx, b.frame(all, 12))
		fmt.Println("b write", err)
		fmt.Println(b.Commit(ctx))
		show("after b commit")
		fmt.Println(a.Commit(ctx))
		show("after a commit")
		fmt.Println(a.Close(), b.Close())
		show("end")
	})
})
