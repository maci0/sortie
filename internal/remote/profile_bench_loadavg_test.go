package remote

import "testing"

// A load average spelling "nan" or "inf" parses through float()
// and would reach the saved report as bare NaN/Infinity (not JSON); a line with fewer than
// three numbers would shift the 5- and 15-minute values into the 1- and 5-minute positions.
// Either reading is named on stderr and left out.
func TestBenchLoadAverageFinite(t *testing.T) {
	const probe = `import contextlib, io, os, sys, tempfile
sys.path.insert(0, sys.argv[1])
import profile_bench
with tempfile.TemporaryDirectory() as d:
    good, bad = os.path.join(d, "good"), os.path.join(d, "bad")
    for path, body in ((good, "0.52 0.58 0.59 1/123 4567\n"), (bad, "nan 0.58 inf\n")):
        with open(path, "w", encoding="utf-8") as f:
            f.write(body)
    want = [0.52, 0.58, 0.59]
    got = profile_bench.load_average(good)
    if got != want:
        print("good", got, "want", want)
        sys.exit(1)
    buf = io.StringIO()
    with contextlib.redirect_stderr(buf):
        got = profile_bench.load_average(bad)
    if got != [] or "LOADAVG not three finite numbers" not in buf.getvalue():
        print("bad", got, repr(buf.getvalue()))
        sys.exit(1)
    # The three positions are the 1/5/15-minute windows: a line with fewer numbers would be
    # saved with the 5-minute value read as the 1-minute one.
    short = os.path.join(d, "short")
    with open(short, "w", encoding="utf-8") as f:
        f.write("0.52 0.58\n")
    buf = io.StringIO()
    with contextlib.redirect_stderr(buf):
        got = profile_bench.load_average(short)
    if got != [] or "LOADAVG not three finite numbers" not in buf.getvalue():
        print("short", got, repr(buf.getvalue()))
        sys.exit(1)
`
	probePython(t, "load_average", nil, probe)
}
