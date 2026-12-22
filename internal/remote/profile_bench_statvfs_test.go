package remote

import "testing"

// Some FUSE and network mounts report statvfs f_frsize 0, so
// f_blocks*f_frsize would save a real disk as 0 bytes free and 0 total; the size falls back to
// f_bsize as df does.
func TestBenchDiskFactsBlockSize(t *testing.T) {
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench
# fields: bsize frsize blocks bfree bavail files ffree favail flag namemax
zero_frsize = os.statvfs_result((4096, 0, 1000, 500, 250, 0, 0, 0, 0, 255))
if profile_bench.fs_block_size(zero_frsize) != 4096:
    print("frsize 0 unit", profile_bench.fs_block_size(zero_frsize), "want bsize 4096")
    sys.exit(1)
normal = os.statvfs_result((4096, 8192, 1000, 500, 250, 0, 0, 0, 0, 255))
if profile_bench.fs_block_size(normal) != 8192:
    print("unit", profile_bench.fs_block_size(normal), "want frsize 8192")
    sys.exit(1)
`
	probePython(t, "fs_block_size", nil, probe)
}
