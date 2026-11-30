import statistics
import sys
from collections import defaultdict

rows = defaultdict(list)
for f in sys.argv[1:]:
    for line in open(f):
        c = line.rstrip("\n").split("\t")
        m = dict(kv.split("=") for kv in c[4].split())
        rows[c[0]].append((float(c[1]), int(c[2]), int(c[3]), int(m["mallocs"]), int(m["totalalloc"])))
print("bin\truns\twall_med_s\tinstr_med_M\tinstr_min_M\tpeak_MB\tmallocs\ttotalalloc_MB")
for k in sorted(rows):
    r = rows[k]
    med = lambda i: statistics.median(x[i] for x in r)
    print(f"{k}\t{len(r)}\t{med(0):.2f}\t{med(1)/1e6:.0f}\t{min(x[1] for x in r)/1e6:.0f}\t{med(2)/2**20:.1f}\t{med(3):.0f}\t{med(4)/2**20:.1f}")
