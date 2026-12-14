package main

import (
	"fmt"
	"os"

	"github.com/xcvbn13/server-bridge/internal/agent"
	"github.com/xcvbn13/server-bridge/internal/server"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "server":
		server.Run()
	case "agent":
		agent.Run(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Server Bridge

  server-bridge server                 Run the web/relay server
  server-bridge agent --token <t> --server <url>   Enroll this Pi
  server-bridge agent                  Connect using the saved config

Agent flags: --config, --server, --token, --name, --vnc-addr, --shell, --shell-user, --file-root`)
	os.Exit(2)
}
