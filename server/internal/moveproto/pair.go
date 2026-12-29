package moveproto

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const PairLifetime = 12 * time.Hour

// PairCode is a human comparison value for one live TLS 1.3 connection.
// It is never an enrollment secret or a public authorization method.
func PairCode(cs *tls.ConnectionState) (string, error) {
	if cs == nil || cs.Version != tls.VersionTLS13 || !cs.HandshakeComplete {
		return "", errors.New("pairing requires TLS 1.3")
	}
	b, err := cs.ExportKeyingMaterial("EXPORTER-LitePlay-Move-Pair-v1", nil, 8)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%08d", binary.BigEndian.Uint64(b)%100000000), nil
}
