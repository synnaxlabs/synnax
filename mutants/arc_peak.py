# Inserts the peak specs into the Arc task spec: peak.py <file> <main|old>
import sys
path, form = sys.argv[1], sys.argv[2]
src = open(path).read()
call = "()" if form == "main" else ""
start = ("""			startText(ctx, prog, "peak")
""" if form == "main" else """			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "peak",
				Type:   arctask.Type,
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(
				newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
			)
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(true)).To(Succeed()) }()
""")
subject = "				ControlSubject: testSubject,\n" if form == "main" else ""
entries = {
    "old": """		Entry("=> with 490 only", "%[1]s > 500 => abort", "", []float64{490}, 0),
		Entry("=> with 490, 510", "%[1]s > 500 => abort", "", []float64{490, 510}, 1),
		Entry("=> with 510, 490", "%[1]s > 500 => abort", "", []float64{510, 490}, 1),
""",
}
entries["main"] = entries["old"] + """		Entry("a function on each sample, with 510, 490",
			"%[1]s -> take()",
			"func take() {x f64} { if x > 500.0 { %[2]s = 1 } }",
			[]float64{510, 490}, 1),
		Entry("a function on each sample, with 490 only",
			"%[1]s -> take()",
			"func take() {x f64} { if x > 500.0 { %[2]s = 1 } }", []float64{490}, 0),
		Entry("a function that holds the trip => abort, with 510, 490",
			"%[1]s -> tripped() => abort",
			`func tripped() {x f64} bool {
				hit bool $= false
				if x > 500.0 { hit = true }
				return hit
			}`, []float64{510, 490}, 1),
		Entry("a function that holds the trip => abort, with 490 only",
			"%[1]s -> tripped() => abort",
			`func tripped() {x f64} bool {
				hit bool $= false
				if x > 500.0 { hit = true }
				return hit
			}`, []float64{490}, 0),
		Entry("a function that reads the channel, with 490, 510",
			"%[1]s -> look()", "func look() { if %[1]s > 500.0 { %[2]s = 1 } }",
			[]float64{490, 510}, 1),
		Entry("a function that reads the channel, with 510, 490",
			"%[1]s -> look()", "func look() { if %[1]s > 500.0 { %[2]s = 1 } }",
			[]float64{510, 490}, 1),
		Entry("select, true: abort, with 490, 510",
			"%[1]s > 500 -> select() -> { true: abort }", "", []float64{490, 510}, 1),
		Entry("select, true: abort, with 510, 490",
			"%[1]s > 500 -> select() -> { true: abort }", "", []float64{510, 490}, 1),
"""
spec = """	DescribeTable("Peak: one series into a stage",
		func(ctx SpecContext, line, function string, samples []float64, want int) {
			p := createVirtualCh(ctx, "peak_p", telem.Float64T)
			out := createVirtualCh(ctx, "peak_out", telem.Uint8T)
			start := createVirtualCh(ctx, "peak_start", telem.Uint8T)
			named := func(s string) string {
				s = strings.ReplaceAll(s, "%[1]s", p.Name)
				return strings.ReplaceAll(s, "%[2]s", out.Name)
			}
			prog := arc.Text{Raw: named(function) + `
				sequence main""" + call + """ {
					stage watch {
						` + named(line) + `
					}
					stage abort {
						1 -> ` + out.Name + `
					}
				}
				` + start.Name + ` => main""" + call + """
			`}
			responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
			defer stop()
""" + start + """			time.Sleep(50 * time.Millisecond)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:  channel.Keys{start.Key(), p.Key()},
				Start: telem.Now(),
""" + subject + """			}))
			Expect(
				w.Write(frame.NewUnary(start.Key(), telem.NewSeriesV[uint8](1))),
			).To(BeTrue())
			time.Sleep(100 * time.Millisecond)
			Expect(
				w.Write(frame.NewUnary(p.Key(), telem.NewSeries(samples))),
			).To(BeTrue())
			fired := 0
			for done := time.After(time.Second); ; {
				select {
				case res := <-responses:
					for _, s := range res.Frame.Get(out.Key()).Series {
						for _, v := range s.Unmarshal[uint8]() {
							if v == 1 {
								fired = 1
							}
						}
					}
					continue
				case <-done:
				}
				break
			}
			Expect(w.Close()).To(Succeed())
			Expect(fired).To(Equal(want))
		},
""" + entries[form] + """	)

"""
at = '	Describe("Factory.ConfigureTask", func() {\n'
assert src.count(at) == 1
src = src.replace(at, spec + at)
if '	"strings"\n' not in src:
    src = src.replace('	"slices"\n', '	"slices"\n	"strings"\n', 1)
open(path, "w").write(src)
