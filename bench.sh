#!/usr/bin/env bash
# qmdx repeatable benchmark script
# Usage: ./bench.sh [query]
set -euo pipefail
export PATH="/usr/local/go/bin:$PATH"

QUERY="${1:-how does memory retrieval work in agents}"
BINARY="./qmdx"
OUT_DIR="/tmp/qmdx-perf-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$OUT_DIR"

ms_elapsed() {
  local start="$1" end="$2"
  echo $(( (end - start) / 1000000 ))
}

echo "=== Building ==="
go build -o "$BINARY" .
echo "Built OK"

echo ""
echo "=== Timing breakdown (--timings) ==="
"$BINARY" search --timings "$QUERY" | tee "$OUT_DIR/timings.json" \
  | jq '{total_ms: .totalDurationMs, call_count: (.timings|length), variant_count: (.variants|length), per_call: [.timings[] | {v: .variant[:40], mode: .mode, ms: .durationMs}]}'

echo ""
echo "=== Wall-clock runs (5x) ==="
TIMES=()
for i in $(seq 1 5); do
  T0=$(date +%s%N)
  "$BINARY" search "$QUERY" > /dev/null
  T1=$(date +%s%N)
  MS=$(ms_elapsed "$T0" "$T1")
  echo "  run $i: ${MS}ms"
  TIMES+=("$MS")
done

MIN="${TIMES[0]}"
MAX="${TIMES[0]}"
SUM=0
for t in "${TIMES[@]}"; do
  (( t < MIN )) && MIN=$t || true
  (( t > MAX )) && MAX=$t || true
  SUM=$(( SUM + t ))
done
AVG=$(( SUM / ${#TIMES[@]} ))
echo "  min=${MIN}ms  max=${MAX}ms  avg=${AVG}ms"

echo ""
echo "=== Raw qmd subprocess latency (isolated) ==="
NVM_QMD="$HOME/.nvm/versions/node/v22.22.0/bin/qmd"
if [ -x "$NVM_QMD" ]; then
  QMD_ACTUAL="$NVM_QMD"
else
  QMD_ACTUAL="qmd"
fi
echo "  qmd binary: $QMD_ACTUAL"

T0=$(date +%s%N)
"$QMD_ACTUAL" query "memory retrieval" -c memory-root-main --json > /dev/null 2>&1 || true
T1=$(date +%s%N)
echo "  qmd query latency:  $(ms_elapsed "$T0" "$T1")ms"

T0=$(date +%s%N)
"$QMD_ACTUAL" search "memory retrieval" -c memory-root-main --json > /dev/null 2>&1 || true
T1=$(date +%s%N)
echo "  qmd search latency: $(ms_elapsed "$T0" "$T1")ms"

echo ""
echo "=== Go benchmarks (NLP functions) ==="
if ls ./*_test.go 1>/dev/null 2>&1; then
  go test -bench=. -benchmem -count=3 ./... | tee "$OUT_DIR/bench.txt"
else
  echo "  No _test.go files — skipping (see plan Phase 2.2)"
fi

echo ""
echo "=== Summary ==="
jq -r '"  --timings total_ms: \(.totalDurationMs)  variants: \(.variants|length)  calls: \(.timings|length)"' "$OUT_DIR/timings.json"
echo "  Wall clock avg: ${AVG}ms (5 runs)"
echo ""
echo "Results saved to: $OUT_DIR"
