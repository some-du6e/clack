module github.com/some-du6e/clack

go 1.24.9

require (
	gioui.org v0.10.3
	gioui.org/x v0.10.3
	github.com/coder/websocket v1.8.15
	github.com/gen2brain/malgo v0.11.27
	github.com/godbus/dbus/v5 v5.2.4
	github.com/hajimehoshi/go-mp3 v0.3.4
	github.com/kazzmir/opus-go v1.4.0
	github.com/pion/dtls/v3 v3.1.15
	github.com/pion/interceptor v0.1.51
	github.com/pion/rtcp v1.2.20
	github.com/pion/rtp v1.10.6
	github.com/pion/webrtc/v4 v4.2.26
	github.com/refraction-networking/utls v1.8.2
	github.com/thesyncim/goh264 v0.0.0-20260714162114-14b36a2bfcc4
	golang.org/x/exp v0.0.0-20250408133849-7e4ce0ab07d0
	golang.org/x/image v0.33.0
	golang.org/x/sys v0.41.0
)

require rsc.io/qr v0.2.0

require (
	github.com/andybalholm/brotli v1.0.6
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.17.4 // indirect
	github.com/pion/datachannel v1.6.3 // indirect
	github.com/pion/ice/v4 v4.4.8 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/mdns/v2 v2.2.2 // indirect
	github.com/pion/randutil v0.1.0 // indirect
	github.com/pion/sctp v1.12.0 // indirect
	github.com/pion/sdp/v3 v3.0.20 // indirect
	github.com/pion/srtp/v3 v3.1.3 // indirect
	github.com/pion/stun/v4 v4.0.1 // indirect
	github.com/pion/transport/v5 v5.1.4 // indirect
	github.com/pion/turn/v5 v5.1.3 // indirect
	github.com/wlynxg/anet v0.0.5 // indirect
	golang.org/x/crypto v0.48.0 // indirect
	golang.org/x/time v0.14.0 // indirect
)

require (
	gioui.org/shader v1.0.9 // indirect
	git.wow.st/gmp/jni v0.0.0-20210610011705-34026c7e22d0 // indirect
	github.com/VoiceBlender/rnnoise-go v0.3.0
	github.com/go-ole/go-ole v1.2.6 // indirect
	github.com/go-text/typesetting v0.3.5
	github.com/tetratelabs/wazero v1.11.0
	golang.org/x/exp/shiny v0.0.0-20250408133849-7e4ce0ab07d0 // indirect
	golang.org/x/net v0.50.0
	golang.org/x/text v0.34.0
)

// Gio v0.10.3 with a fix for an index-out-of-range panic in gpu.drawLayers
// (third_party/gioui.org/CLACK_PATCHES.md). Drop when upstream has it.
replace gioui.org => ./third_party/gioui.org

// go-text/typesetting v0.3.5 parsing a font's glyphs as they're used and
// reading in-memory fonts' tables without copying them
// (third_party/typesetting/CLACK_PATCHES.md). Drop when upstream has both.
replace github.com/go-text/typesetting => ./third_party/typesetting

// RNNoise for the huddle microphone's noise suppression (pure Go, BSD-3).
// Upstream v0.3.0 declares go 1.26; third_party/rnnoise-go is that release
// with go.mod lowered to 1.24 (third_party/rnnoise-go/CLACK_PATCHES.md).
replace github.com/VoiceBlender/rnnoise-go => ./third_party/rnnoise-go

// coder/websocket v1.8.15 without its browser backend, so the browser demo
// (cmd/clack-web) speaks websockets over its in-memory connections
// (third_party/websocket/CLACK_PATCHES.md). Elsewhere it's upstream's code.
replace github.com/coder/websocket => ./third_party/websocket
