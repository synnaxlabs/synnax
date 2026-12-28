import json,os,sys
d=os.getcwd(); z=d+"/testdata/zz/"; o={}; r=d+"/internal/recovery/"
if "brk" in sys.argv: o.update({r+f[:-4]:z+"brk/"+f for f in os.listdir(z+"brk")})
if "twin" in sys.argv:
    o.update({d+"/internal/recoveryold/"+f[:-4]:z+"old/"+f for f in os.listdir(z+"old")})
    o[d+"/zz_old_repair.go"]=z+"zz_old_repair.go.txt"; o[d+"/repair_test.go"]=z+"repair_test.go.txt"
json.dump({"Replace":o},open(sys.argv[1],"w"))
