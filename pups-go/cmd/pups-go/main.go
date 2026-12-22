// pups-go: the Personal Upload Server (RFC-6) as a stand-alone server with built-in HTTPS.
//
//	pups-go [-config config.json]
package main

import (
	"flag"
	"fmt"
	"os"

	"pups-go/pups"
)

func main() {
	config := flag.String("config", "config.json", "the configuration file")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println("pups-go", pups.VERSION)
		return
	}
	cfg, server, err := pups.LoadConfig(*config)
	if err != nil {
		fmt.Fprintln(os.Stderr, "PUPS is not configured correctly:", err)
		os.Exit(1)
	}
	if err := pups.Serve(cfg, server); err != nil {
		fmt.Fprintln(os.Stderr, "pups-go:", err)
		os.Exit(1)
	}
}
