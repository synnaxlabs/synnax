import sys
f='cesium/writer_floor.go'; T=open(f).read()
def sub(old,new):
    global T
    assert T.count(old)==1,(old,T.count(old)); T=T.replace(old,new)
M={
 'floor-stamps':lambda:sub('w.stamps != nil || w.adapt','w.adapt'),
 'floor-adapt':lambda:sub(' || w.adapt != nil',''),
 'floor-unstored':lambda:sub(' || w.unstored',''),
 'floor-max':lambda:sub('w.floor = max(w.floor, end)','w.floor = end'),
 'floor-keeps-past':lambda:sub('return w.st.Gained(k).End > w.floor','return false && w.st.Gained(k).End > w.floor'),
 'floor-drops-always':lambda:sub('return w.st.Gained(k).End > w.floor','return true || w.st.Gained(k).End > w.floor'),
 'gain-clock':lambda:sub('if k == w.clock {\n				continue','if k == w.clock && w.floor < 0 {\n				continue'),
 'gain-some-keys':lambda:sub('			return 0\n		}\n		g := w.st','			continue\n		}\n		g := w.st'),
 'gain-two-sessions':lambda:sub('g.Session == 0 || (from.Session != 0 && g.Session != from.Session)','g.Session == 0'),
 'gain-no-session':lambda:sub('g.Session == 0 || (from','(from'),
 'gain-max':lambda:sub('max(from.End, g.End)','g.End'),
 'raise-last':lambda:sub('at := max(w.floor, w.last+1)','at := w.floor'),
 'raise-sent':lambda:sub('	w.sent = w.in.last\n','	w.sent = max(w.sent, 0)\n'),
 'raise-floor-stays':lambda:sub('	if w.in.first >= at {\n		w.floor = 0\n','	if w.in.first >= at {\n'),
 'raise-clone':lambda:sub('s.Data = bytes.Clone(s.Data)','_ = bytes.Clone(s.Data)'),
 'raise-shallow':lambda:sub('fr = fr.ShallowCopy()','_ = fr.ShallowCopy()'),
 'raise-held':lambda:sub(' || w.in.held',''),
 'in-largest':lambda:sub('in.largest = max(in.largest, telem.TimeSpan(at-stamp(i)))','in.largest = telem.TimeSpan(at - stamp(i))'),
 'in-moved':lambda:sub('in.moved, in.step = int64(i), 0','in.moved, in.step = int64(n), 0'),
 'in-step-kept':lambda:sub('in.moved, in.step = int64(i), 0','in.moved = int64(i)'),
 'in-step-border':lambda:sub('for i++; i < n; i++ {','for i = max(i, 1); i < n; i++ {'),
 'in-next':lambda:sub('	if i == n {\n		return at','	if i == n {\n		return at - 1'),
 'in-next-none':lambda:sub('	if i == n {\n		return at','	if i == n {\n		return 0'),
 'take-raised':lambda:sub('	w.raised = false\n',''),
 'take-count':lambda:sub('			lk.moved = MovedSamples{}\n',''),
 'take-key':lambda:sub('			lk.moved.Key = lk.ch.Key\n',''),
 'store-moving':lambda:sub('	lk.moving = MovedSamples{}\n',''),
 'store-none':lambda:sub('	if lk.moving.Count == 0 {\n		return false','	if lk.moving.Count == 0 {\n		return true'),
 'add-largest':lambda:sub('m.Largest = max(m.Largest, largest)','m.Largest = largest'),
 'moving-last':lambda:sub('moving = moving || g.floor != 0','moving = g.floor != 0'),
}
if len(sys.argv)==1: print(' '.join(M)); sys.exit()
M[sys.argv[1]](); open(f,'w').write(T)
