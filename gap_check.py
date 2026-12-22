import sys
ST='core/pkg/service/framer/streamer/throttle.go'; RL='core/pkg/distribution/framer/relay/streamer.go'
I='core/pkg/service/sift/ingest/'; A='core/pkg/service/arc/'
C='arc/go/stl/channels/state.go'
M={
'12978':{
 'join':(ST,'	if res.Aligned {','	if res.Aligned && t.rate < 0 {'),
 'order':(ST,'''	if err := t.send(sCtx, &t.fr, false); err != nil {
		return err
	}
	return t.send(sCtx, &t.calculated, true)''','''	if err := t.send(sCtx, &t.calculated, true); err != nil {
		return err
	}
	return t.send(sCtx, &t.fr, false)'''),
 'calc-lost':(ST,'	return t.send(sCtx, &t.calculated, true)','	return nil'),
 'mark-lost':(RL,'				Aligned: r.Aligned,\n',''),
},
'12974':{
 'starts-off':(I+'encode.go','if c == nil || s.ts < starts[i] {','if c == nil {'),
 'starts-live':(I+'encode.go','		starts[i] = from[ch.Key()]\n','		starts[i] = from[ch.Key()] + 1\n'),
 'through':(I+'encode.go','if a < next || ts >= through {','if a < next {'),
 'twice':(I+'encode.go','if a < next || ts >= through {','if (a < next && ts < 0) || ts >= through {'),
 'hold-none':(I+'reader.go','if err != nil || !stored {','if err != nil || (!stored && ctx == nil) {'),
 'cover-upper':(I+'encode.go','held.Lower <= bounds.Lower && held.Upper >= bounds.Upper','held.Lower <= bounds.Lower'),
 'rest-lost':(I+'ingest.go','rest = rest.from(r.through, data)','rest = make(keyed)'),
 'stored-clock':(I+'ingest.go','(clock == 0 || s.Clock == clock)','(clock == 0 || s.Clock != 0)'),
 'unsent':(I+'reader.go','if unsent && after.alignment.SampleIndex() == 0 {','if unsent && after.alignment.SampleIndex() == 1<<31 {'),
 'name-long':(I+'flow.go',' || len(name) > maxNameLength',''),
 'name-taken':(I+'flow.go','name == "" || taken ||','name == "" || (taken && name == "") ||'),
 'last':(I+'encode.go','max(b.last[i], s.ts+1)','max(b.last[i], s.ts)'),
},
'12973':{
 'no-resync':(A+'table.go','				t.resyncs.Add(tx, a.Base().Key)\n				return nil\n			},\n		},','				_, _ = tx, a\n				return nil\n			},\n		},'),
 'types-live':(A+'task/task.go','if dt, ok := t.dataTypes[channel.Key(d.Key)]; ok {','if dt, ok := t.dataTypes[channel.Key(d.Key)]; ok && dt == "" {'),
 'writer-types':(A+'task/task.go','return writeKeys.Contains(key)\n			},','return key == 0 && writeKeys.Contains(key)\n			},'),
 'warn-each':(C,'			b.truncated = true\n',''),
 'warn-never':(A+'task/task.go','		d.warnTruncated(ctx, tr)\n','		_ = tr\n'),
}}
pr=M[sys.argv[1]]
if len(sys.argv)==2: print(' '.join(pr)); sys.exit()
f,a,b=pr[sys.argv[2]]; t=open(f).read(); assert t.count(a)==1,(sys.argv[2],t.count(a)); open(f,'w').write(t.replace(a,b))
