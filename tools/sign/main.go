// Command sign manages the release key that lets the privileged helper
// update itself without a prompt (internal/bundlesig).
//
//	go run ./tools/sign keygen -out ~/easytier-mygo-release.key
//	    writes the private key (keep it secret: a GitHub secret, never the
//	    repository) and prints the public key for internal/bundlesig/release.pub
//	go run ./tools/sign sign -dir resources/linux-amd64/bin -version 0.1.0
//	    signs a bundle with the key in $EASYTIER_MYGO_SIGNING_KEY
package main

import (
	"fmt"
	"os"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/MyGo-Helper/signcli"
)

// main preserves the existing command and environment names with independent release keys.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

// run executes a signing command using only this application's allowlist and environment.
func run(args []string) error {
	return (signcli.Config{KeyEnv: "EASYTIER_MYGO_SIGNING_KEY", PQEnv: "EASYTIER_MYGO_SIGNING_PQ_KEY", Files: bundlesig.Files, RequirePQ: bundlesig.RequiresPQ()}).Run(args)
}
