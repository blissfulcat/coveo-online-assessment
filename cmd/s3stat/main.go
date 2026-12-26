// Command s3stat reports storage statistics and estimated cost for S3 buckets.
package main

import (
	"fmt"
	"os"
)

// Populated at build time via -ldflags (see .goreleaser.yaml and Makefile).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Printf("s3stat %s (commit %s, built %s)\n", version, commit, date)
		return
	}
	fmt.Println("s3stat: not implemented yet; run with --version")
}
