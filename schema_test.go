package volume

import (
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

func TestTheRowTakesTheFieldsOfAVolumeAndNothingElse(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{
		"#VolumeFields": {
			`{}`:                                            true,
			`{"from":"models","type":"volume"}`:             true,
			`{"host":"~/shop","lease":"shared"}`:            true,
			`{"host":"$CHARLY_DATA_HOME/x"}`:                true,
			`{"type":"encrypted","config":{"any":[1]}}`:     true,
			`{"external":true}`:                             true,
			`{"pull":[{"url":"https://x.org/a.tar"}]}`:      true,
			`{"type":"tmpfs"}`:                              false,
			`{"host":"shop"}`:                               false,
			`{"host":"$HOME/shop"}`:                         false,
			`{"lease":"many"}`:                              false,
			`{"path":"/data"}`:                              false,
			`{"pull":[{"url":"https://x.org/a","to":"/"}]}`: false,
		},
		"#VolumeKind": {
			`{"create":{"type":"bind"},"top":["create"]}`:  true,
			`{"create":{"type":"bind"},"top":["connect"]}`: false,
		},
	})
}
