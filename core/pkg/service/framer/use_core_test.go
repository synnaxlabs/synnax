package framer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	nodekey "github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var testUseSubject = control.Subject{Name: "use_writer"}

type useCore struct {
	svc *framer.Service
	n   testutil.Node
	cfg framer.ServiceConfig
}

func openUseCore(ctx SpecContext) *useCore {
	GinkgoHelper()
	n := testutil.NewNode(ctx)
	cfg := newFramerConfig(ctx, n)
	c := &useCore{n: n, cfg: cfg, svc: MustOpen(framer.OpenService(ctx, cfg))}
	StartRun(c.svc.Run)
	return c
}

func (c *useCore) create(ctx SpecContext, ch channel.Channel) channel.Channel {
	GinkgoHelper()
	Expect(c.n.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.cfg.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

func (c *useCore) stored(
	ctx SpecContext, name string, dt telem.DataType,
) (index, data channel.Key) {
	GinkgoHelper()
	i := c.create(ctx, channel.Channel{
		Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
	})
	d := c.create(ctx, channel.Channel{
		Name: name, DataType: dt, LocalIndex: i.LocalKey,
	})
	return i.Key(), d.Key()
}

func (c *useCore) calc(
	ctx SpecContext, name, expression string, dt telem.DataType,
) (channel.Channel, string) {
	GinkgoHelper()
	return c.create(ctx, channel.Channel{
		Name: name, DataType: dt, Virtual: true, Leaseholder: nodekey.KeyFree,
		Expression: "return " + expression,
	}), "0.62 (no primary)"
}

func useKeys(calc channel.Channel) channel.Keys {
	return channel.Keys{calc.Key(), calc.Index()}
}

func useStampsOf(
	fr framer.Frame, calc channel.Channel, _ telem.Series, n int,
) []telem.TimeStamp {
	all := fr.Get(calc.Index()).Series
	if n >= len(all) {
		return nil
	}
	return all[n].Unmarshal[telem.TimeStamp]()
}

func useAttach(s framer.Streamer) (
	confluence.Inlet[framer.StreamerRequest],
	confluence.Outlet[framer.StreamerResponse],
) {
	return confluence.Attach(s, 100, 100)
}
