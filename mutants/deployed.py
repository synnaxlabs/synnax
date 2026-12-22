# Inserts the two proofs for SY-8250 into the Arc task spec.
import sys
p = sys.argv[1]; s = open(p).read()
at = '		It("Should name the channel of a storage error that an exit returns",\n'
assert s.count(at) == 1
s = s.replace(at, '''		DescribeTable("Deployed: what an Arc writes for a group of samples",
			func(ctx SpecContext, program string, frames [][]int) {
				pIdx, p := createIndexed(ctx, "dep_p")
				qIdx, q := createIndexed(ctx, "dep_q")
				outIdx, outA := createIndexed(ctx, "dep_a")
				outB := channel.Channel{
					Name:       "dep_b_" + uuid.New().String()[:8],
					LocalIndex: outIdx.LocalKey,
					DataType:   telem.Uint8T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &outB)
				})).To(Succeed())
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "deployed",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				prog := arc.Text{Raw: strings.NewReplacer(
					"SRC_P", p.Name, "SRC_Q", q.Name, "OUT_A", outA.Name, "OUT_B", outB.Name,
				).Replace(program)}
				t := MustSucceed(newTextFactory(ctx, prog).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
					To(Succeed())
				first := telem.Now().Add(telem.Hour)
				for _, group := range frames {
					keys := []channel.Key{pIdx.Key(), p.Key()}
					if group[0] == 1 {
						keys = []channel.Key{qIdx.Key(), q.Key()}
					}
					var (
						stamps []telem.TimeStamp
						values []uint8
					)
					for _, ms := range group[1:] {
						stamps = append(
							stamps,
							first.Add(telem.TimeSpan(ms)*telem.Millisecond),
						)
						values = append(values, uint8(ms))
					}
					data := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
					// A group 2 is one frame with both: q lies 5 ms after p. In a group 3, q
					// has only the first sample.
					if group[0] >= 2 {
						keys = append(keys, qIdx.Key(), q.Key())
						later := make([]telem.TimeStamp, len(stamps))
						for i, stamp := range stamps {
							later[i] = stamp.Add(5 * telem.Millisecond)
						}
						if group[0] == 3 {
							later, values = later[:1], values[:1]
						}
						data = append(data, telem.NewSeries(later), telem.NewSeries(values))
					}
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          stamps[0],
						ControlSubject: testSubject,
					}))
					Expect(w.Write(frame.NewMulti(keys, data))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					time.Sleep(100 * time.Millisecond)
				}
				time.Sleep(500 * time.Millisecond)
				stat := retrieve(ctx, svcTask)
				GinkgoWriter.Printf(
					"DEPLOYED %q\\n  status %s, running %v: %q %q\\n",
					program, stat.Variant, stat.Details.Running, stat.Message,
					stat.Description,
				)
				for name, out := range map[string]channel.Channel{"a": outA, "b": outB} {
					values, stamps := readStored(ctx, outIdx, out)
					after := make([]string, len(stamps))
					for i, stamp := range stamps {
						after[i] = telem.TimeSpan(stamp - first).String()
					}
					GinkgoWriter.Printf(
						"  stored %s: values %v, times after the first sample %v\\n",
						name, values, after,
					)
				}
				GinkgoWriter.Printf("  stop gives: %v\\n", t.Stop(ctx))
			},
			Entry("one: an expression", "SRC_P * 2 -> OUT_A\\n", [][]int{{0, 0, 10}}),
			Entry("one: a function",
				"func f() {x u8} u8 { return x * 2 }\\nSRC_P -> f() -> OUT_A\\n",
				[][]int{{0, 0, 10}}),
			Entry("two: functions, single samples in turn",
				"func f() {x u8} u8 { return x }\\nfunc g() {x u8} u8 { return x }\\n"+
					"SRC_P -> f() -> OUT_A\\nSRC_Q -> g() -> OUT_B\\n",
				[][]int{{0, 0}, {1, 5}, {0, 10}, {1, 15}, {0, 20}}),
			Entry("two: functions, groups whose times alternate",
				"func f() {x u8} u8 { return x }\\nfunc g() {x u8} u8 { return x }\\n"+
					"SRC_P -> f() -> OUT_A\\nSRC_Q -> g() -> OUT_B\\n",
				[][]int{{0, 0, 10}, {1, 5, 15}, {0, 20, 30}, {1, 25, 35}}),
			Entry("three: functions, p and q in one frame, one sample each",
				"func f() {x u8} u8 { return x }\\nfunc g() {x u8} u8 { return x }\\n"+
					"SRC_P -> f() -> OUT_A\\nSRC_Q -> g() -> OUT_B\\n",
				[][]int{{2, 0}, {2, 10}, {2, 20}}),
			Entry("three: functions, p and q in one frame, two samples each",
				"func f() {x u8} u8 { return x }\\nfunc g() {x u8} u8 { return x }\\n"+
					"SRC_P -> f() -> OUT_A\\nSRC_Q -> g() -> OUT_B\\n",
				[][]int{{2, 0, 10}, {2, 20, 30}}),
			Entry("three: expressions, p and q in one frame, two samples each",
				"SRC_P * 1 -> OUT_A\\nSRC_Q * 1 -> OUT_B\\n",
				[][]int{{2, 0, 10}, {2, 20, 30}}),
			Entry("four: functions, one frame, two samples of p and one of q",
				"func f() {x u8} u8 { return x }\\nfunc g() {x u8} u8 { return x }\\n"+
					"SRC_P -> f() -> OUT_A\\nSRC_Q -> g() -> OUT_B\\n",
				[][]int{{3, 0, 10}, {3, 20, 30}}),
			Entry("four: expressions, one frame, two samples of p and one of q",
				"SRC_P * 1 -> OUT_A\\nSRC_Q * 1 -> OUT_B\\n",
				[][]int{{3, 0, 10}, {3, 20, 30}}),
			Entry("two: expressions, groups whose times alternate",
				"SRC_P * 1 -> OUT_A\\nSRC_Q * 1 -> OUT_B\\n",
				[][]int{{0, 0, 10}, {1, 5, 15}, {0, 20, 30}, {1, 25, 35}}),
		)

''' + at)
open(p, "w").write(s)
