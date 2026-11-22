// avda-mcp connects an agent client to a running AVDA instance over stdio MCP.
// All application reads are proxied through the existing AVDA HTTP API.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"avda/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	baseURL := strings.TrimSpace(os.Getenv("AVDA_URL"))
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8787"
	}
	api, err := mcpserver.NewAPI(baseURL, os.Getenv("AVDA_ADMIN_TOKEN"))
	if err != nil {
		return err
	}
	server, err := mcpserver.New(api)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.MCP().Run(ctx, &mcp.StdioTransport{}); err != nil {
		return err
	}
	return nil
}
