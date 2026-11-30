#!/bin/bash
# usage: bench.sh N bin1 bin2 ...  (interleaved runs, GOMAXPROCS=1; one TSV line per run)
n=$1; shift
for ((k = 0; k < n; k++)); do
  for b in "$@"; do
    out=$( { GOMAXPROCS=1 /usr/bin/time -l "$b" >/dev/null; } 2>&1 )
    real=$(echo "$out" | awk '/real/ {print $1}')
    ins=$(echo "$out" | awk '/instructions retired/ {print $1}')
    rss=$(echo "$out" | awk '/peak memory footprint/ {print $1}')
    meas=$(echo "$out" | grep MEAS | sed 's/MEAS //')
    printf '%s\t%s\t%s\t%s\t%s\n' "$(basename "$b")" "$real" "$ins" "$rss" "$meas"
  done
done
