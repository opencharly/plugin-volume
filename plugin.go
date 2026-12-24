// Package volume serves the kind `volume`: a named volume with its own lifecycle. `validate` holds a node to
// the deployments that mount it and to the other volumes of the load (D-VAL-18).
//
// Core calls NewServer in its own process for the copy its binary carries, and cmd/serve starts the
// same server as a process of its own (D-CORE-4, D-PROTO-3).
package volume

import (
	"embed"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
)

//go:embed schema cue.mod
var schema embed.FS

// NewServer is the plugin's method-table server.
func NewServer() pb.CharlyServer {
	return sdk.NewKindServer("github.com/opencharly/plugin-volume", schema, "schema", map[string]sdk.KindRules{"volume": rules})
}
