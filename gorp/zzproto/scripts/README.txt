Core instance count (SY-7431), main at 383fcada54b:
  bash sample.sh                 # builds 7 roots with -deps -test, private GOCACHE, keeps archives
  python3 collapse.py sample.txt # per package: functions, shaped Gorp bodies, bodies that
                                 # pointer entries remove (struct shapes collapsed)
Result: 436 archives, 1,632,232 functions, 662,879 shaped Gorp bodies, 228,703 removable.
pkg/api/config: 66,482 functions, 32,532 shaped Gorp bodies, 17,147 removable.
api/label_test: 66,805 / 32,663 / 17,147. service_test: 82,557 / 40,727 / 23,234.
