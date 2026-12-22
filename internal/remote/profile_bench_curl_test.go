package remote

import "testing"

// benchCurlVersion stands in for `curl --version`'s first line: the client and the TLS and HTTP
// libraries behind an HTTPS rate.
const benchCurlVersion = "curl 8.5.0 (x86_64-pc-linux-gnu) libcurl/8.5.0 OpenSSL/3.0.11 zlib/1.3 nghttp2/1.59.0"

// The HTTPS rate and its time to first byte are as much curl's TLS
// and HTTP stack as the link's, so the report names the client, as it names the hash library
// behind the CPU rates. A machine with no curl says so: an omitted version could not be told
// from a report written before the field existed.
func TestBenchNamesCurlClient(t *testing.T) {
	stub := stubDir(t, map[string]string{"curl": "echo '" + benchCurlVersion + "'\n"})
	probe := `import contextlib, io, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

os.environ["PATH"] = os.environ["STUB_DIR"] + os.pathsep + os.environ["PATH"]
got = profile_bench.curl_version()
if got != "` + benchCurlVersion + `":
    print("curl version", repr(got))
    sys.exit(1)

os.environ["PATH"] = os.environ["EMPTY_DIR"]
buf = io.StringIO()
with contextlib.redirect_stderr(buf):
    got = profile_bench.curl_version()
if got != "missing":
    print("version with no curl", repr(got))
    sys.exit(1)
if "CURL missing from PATH" not in buf.getvalue():
    print("stderr", repr(buf.getvalue()))
    sys.exit(1)
`
	probePython(t, "curl_version", []string{"STUB_DIR=" + stub, "EMPTY_DIR=" + t.TempDir()}, probe)
}
