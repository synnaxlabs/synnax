import json,os,sys
d=os.path.abspath("internal/state"); z=d+"/testdata/zz/"; o={}
if "brk" in sys.argv: o.update({d+"/"+f[:-4]:z+"brk/"+f for f in os.listdir(z+"brk")})
if "old" in sys.argv: o.update({d+"/"+f[:-4]:z+"base/"+f for f in os.listdir(z+"base")})
for k in ("img-old","img-new"):
    if k in sys.argv: o.update({d+"/"+f[:-4]:z+k+"/"+f for f in os.listdir(z+k)})
json.dump({"Replace":o},open(sys.argv[1],"w"))
