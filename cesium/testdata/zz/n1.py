import json,os,sys
root=os.getcwd()  # cesium
z=root+'/testdata/zz/'
def out(name,m): json.dump({'Replace':m},open(z+name,'w'))
m={}
for f in ['internal/state/stamps.go','internal/state/writer.go','internal/write/config.go','internal/write/group.go','internal/write/place.go','internal/write/time_of.go','internal/write/writer.go']:
    m[root+'/'+f]=z+'old/'+f.replace('/','_')+'.txt'
# the old side keeps the specs of the new one, so only the trace spec is played on it
out('old.json',m)
s=open(root+'/internal/write/group.go').read()
def r(x,y):
    global s
    assert s.count(x)==1,(x,s.count(x)); s=s.replace(x,y)
r('''	if w.stamps != nil {
		err := w.st.StampsDurable(w.clock, w.logged...)''','''	if w.stamps != nil && os.Getenv("BREAK") != "store-no-check" {
		err := w.st.StampsDurable(w.clock, w.logged...)''')
r('''		if len(w.logged) == 0 {
			return nil
		}
''','''		if len(w.logged) == 0 || os.Getenv("BREAK") == "wait-none" {
			return nil
		}
''')
s=s.replace('import (\n','import (\n\t"os"\n',1)
open(z+'group_break.txt','w').write(s)
out('break.json',{root+'/internal/write/group.go':z+'group_break.txt'})
