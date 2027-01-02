package main

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newOrchestrationHandler serves the orchestration tools at /mcp.
//
// JSONResponse: the default event-stream reply is flushed so early that a
// current Traefik (2.11.57, 3.8.3) can drop its connection to us while it still
// reads the reply, and the client sees a complete answer end in an error. A
// plain JSON reply is not flushed early. The tools send nothing but their
// result, so no message is lost by not streaming.
func newOrchestrationHandler(srv *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
}
