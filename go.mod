module world

go 1.26.0

// Build with go1.26.11+, matching core: the 1.25 line is past support, and the
// stdlib fixes it carries (crypto/x509's untrusted intermediates, the net/http
// and HTTP/2 SETTINGS floods, crypto/tls's ECH extension loop, net/http's
// MaxBytesReader header race) are
// the remedy for what the container scan finds in the binary, all of it on the
// public lobby and WebTransport listeners' path. GOTOOLCHAIN=auto treats this
// as a floor: a newer host Go is used as-is, an older one auto-downloads it.
// The x/ packages track core's versions for the same reason; x/net 0.62 is the
// one the scan names, and it requires the 1.26 language line.
// Re-evaluate when bumping the go directive or moving to the 1.27 line.
toolchain go1.26.11

require (
	github.com/Microsoft/go-winio v0.6.2
	github.com/fxamacker/cbor/v2 v2.9.2
	github.com/quic-go/quic-go v0.60.0
	github.com/quic-go/webtransport-go v0.11.1
	golang.org/x/crypto v0.58.0
	golang.org/x/net v0.62.0
	golang.org/x/sys v0.49.0
	gopkg.in/ini.v1 v1.67.3
)

require (
	github.com/dunglas/httpsfv v1.1.0 // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	github.com/x448/float16 v0.8.4 // indirect
	golang.org/x/text v0.43.0 // indirect
)
