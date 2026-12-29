// Package volume serves the kind `volume`: a named volume with its own lifecycle. `validate` holds a node to
// the deployments that mount it and to the other volumes of the load (D-VAL-18). The driver `volume` makes the
// storage of a volume and answers its place (D-VOL-8).
//
// Core calls NewServer in its own process for the copy its binary carries, and cmd/serve starts the
// same server as a process of its own (D-CORE-4, D-PROTO-3).
package volume

import (
	"embed"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

//go:embed schema cue.mod
var schema embed.FS

type server struct {
	*sdk.Meta
	*sdk.KindRow
	*sdk.DriverRow
}

// NewServer is the plugin's method-table server: the kind and the driver of its one word (D-DRV-1).
func NewServer() pb.CharlyServer {
	kind := sdk.NewKindRow(schema, "schema", map[string]sdk.KindRules{"volume": rules})
	drive := sdk.NewDriverRow("volume", sdk.DriverMethods{Realize: realize, Status: status, Transition: transition})
	d := spec.DescribeOutput{Module: "github.com/opencharly/plugin-volume"}
	d.Method.Kind, d.Method.Driver = kind.Method(), drive.Method()
	d.Method.Subcommand = map[string][]spec.Word{"volume": {"run"}}
	return server{sdk.NewMeta(d), kind, drive}
}

// Run answers the `run` row of the command `charly volume` (D-CLI-8).
func (server) Run(stream pb.Charly_RunServer) error {
	return sdk.ServeCommandTable(stream, "volume", command)
}
