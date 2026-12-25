package main

import (
	"path/filepath"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

func init() {
	// Git resolves directory case with -C but needs exact spelling in
	// batch input. EvalSymlinks preserves the caller's case on macOS.
	var realpath func(string, *byte) string
	purego.RegisterLibFunc(&realpath, purego.RTLD_DEFAULT, "realpath")
	gitDirName = func(dir string) string {
		var buf [unix.PathMax]byte
		if path := realpath(dir, &buf[0]); path != "" {
			dir = path
		}
		return filepath.Base(dir)
	}
}
