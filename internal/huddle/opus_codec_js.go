//go:build js

package huddle

import "errors"

// Stand-ins for the browser demo: keeps transpiled libopus (kazzmir/opus-go)
// out of cmd/clack-web's WASM binary.

const (
	OpusApplicationVoIP  = 2048
	OpusApplicationAudio = 2049
)

var errNoOpusCodec = errors.New("opus codec isn't part of the browser demo")

type OpusEncoder struct{}

func NewOpusEncoder(channels, application, bps int, vbr bool) (*OpusEncoder, error) {
	return nil, errNoOpusCodec
}
func (*OpusEncoder) Encode([]int16, int, []byte) ([]byte, error) { return nil, errNoOpusCodec }
func (*OpusEncoder) Close()                                      {}

type OpusDecoder struct{}

func NewOpusDecoder(channels int) (*OpusDecoder, error) { return nil, errNoOpusCodec }
func (*OpusDecoder) Decode([]byte) ([]int16, error)     { return nil, errNoOpusCodec }
func (*OpusDecoder) Close()                             {}
