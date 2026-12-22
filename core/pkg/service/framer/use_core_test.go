package framer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var testUseSubject = control.Subject{Name: "use_writer"}

type useCore struct {
	svc     *framer.Service
	n       testutil.Node
	cfg     framer.ServiceConfig
	creator calctestutil.Creator
}

func openUseCore(ctx SpecContext) *useCore {
	GinkgoHelper()
	n := testutil.NewNode(ctx)
	cfg := newFramerConfig(ctx, n)
	c := &useCore{n: n, cfg: cfg, svc: MustOpen(framer.OpenService(ctx, cfg))}
	c.creator = calctestutil.Creator{
		DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
	}
	StartRun(c.svc.Run)
	return c
}

func (c *useCore) stored(
	ctx SpecContext, name string, dt telem.DataType,
) (index, data channel.Key) {
	GinkgoHelper()
	i := channel.Channel{Name: name + "_time", DataType: telem.TimestampT, IsIndex: true}
	d := channel.Channel{Name: name, DataType: dt}
	Expect(c.n.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := c.cfg.Channel.NewWriter(tx)
		if err := w.Create(ctx, &i); err != nil {
			return err
		}
		d.LocalIndex = i.LocalKey
		return w.Create(ctx, &d)
	})).To(Succeed())
	return i.Key(), d.Key()
}

func (c *useCore) calc(
	ctx SpecContext, name, expression string, _ telem.DataType,
) (channel.Channel, string) {
	GinkgoHelper()
	ch := MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
		Name: name, Expression: "return " + expression,
	}))
	primary := MustSucceed(c.creator.CalculationOf(ctx, ch.Key())).Primary
	if primary == nil {
		return ch, "no primary"
	}
	var p channel.Channel
	Expect(c.cfg.Channel.NewRetrieve().Where(channel.MatchKeys(*primary)).
		Entry(&p).Exec(ctx, c.n.DB)).To(Succeed())
	return ch, p.Name
}

func useKeys(calc channel.Channel) channel.Keys {
	if calc.Index() != 0 {
		return channel.Keys{calc.Key(), calc.Index()}
	}
	return channel.Keys{calc.Key()}
}

func useStampsOf(
	fr framer.Frame, calc channel.Channel, d telem.Series, _ int,
) []telem.TimeStamp {
	clock := calc.Index()
	if clock == 0 {
		clock = channel.Key(d.Clock)
	}
	bounds := d.AlignmentBounds()
	for _, t := range fr.Get(clock).Series {
		held := t.AlignmentBounds()
		if held.Lower <= bounds.Lower && bounds.Upper <= held.Upper {
			from := int(bounds.Lower - held.Lower)
			return t.Unmarshal[telem.TimeStamp]()[from : from+int(d.Len())]
		}
	}
	return nil
}

func useAttach(s framer.Streamer) (
	confluence.Inlet[framer.StreamerRequest],
	confluence.Outlet[framer.StreamerResponse],
) {
	return confluencetestutil.Attach(s)
}
