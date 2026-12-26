# The latencies of a hurl JSON report, for each request of the file, in
# milliseconds. hurl reports the total time of a call in microseconds.
def at($p): .[((length - 1) * $p | floor)];
[.[].entries[] | {
  request: "\(.index) \(.calls[-1].request.method)",
  ms: (.calls[-1].timings.total / 1000)
}]
| group_by(.request)[]
| {request: .[0].request, count: length, ms: (map(.ms) | sort)}
| "\(.request): n=\(.count) p50=\(.ms | at(0.5)) p95=\(.ms | at(0.95)) p99=\(.ms | at(0.99)) max=\(.ms | last) ms"
