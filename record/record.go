package record

import (
	"encoding/binary"
	"fmt"

	"github.com/Crank-Git/entropy53/chain"
)

// version is the only body version this package reads and writes.
const version uint8 = 0x01

// headerLen is the version byte plus the 8-byte round number.
const headerLen = 9

// Body is a decoded record body. It holds no randomness: the client library
// computes that value from Sig and never reads it from a body.
type Body struct {
	Version uint8
	Number  uint64
	Sig     []byte
	// PrevSig is empty on a chain without a previous signature.
	PrevSig []byte
}

// Encode returns the binary layout of b for chain c.
// It returns an error for any body that Decode rejects.
func Encode(c chain.Chain, b Body) ([]byte, error) {
	if b.Version != version {
		return nil, fmt.Errorf("record: version %#x, want %#x", b.Version, version)
	}
	if err := CheckNumber(c, b.Number); err != nil {
		return nil, err
	}
	if len(b.Sig) != c.SigLen {
		return nil, fmt.Errorf("record: signature length %d, want %d", len(b.Sig), c.SigLen)
	}
	if len(b.PrevSig) != c.PrevSigLen {
		return nil, fmt.Errorf("record: previous signature length %d, want %d", len(b.PrevSig), c.PrevSigLen)
	}
	raw := make([]byte, headerLen, headerLen+c.SigLen+c.PrevSigLen)
	raw[0] = version
	binary.BigEndian.PutUint64(raw[1:headerLen], b.Number)
	raw = append(raw, b.Sig...)
	return append(raw, b.PrevSig...), nil
}

// Decode parses raw as a record body of chain c.
// It returns an error for a wrong length, a wrong version or a round number that CheckNumber rejects.
// The length check runs first, so no offset is read from a short body.
func Decode(c chain.Chain, raw []byte) (Body, error) {
	if want := headerLen + c.SigLen + c.PrevSigLen; len(raw) != want {
		return Body{}, fmt.Errorf("record: body length %d, want %d", len(raw), want)
	}
	if raw[0] != version {
		return Body{}, fmt.Errorf("record: version %#x, want %#x", raw[0], version)
	}
	number := binary.BigEndian.Uint64(raw[1:headerLen])
	if err := CheckNumber(c, number); err != nil {
		return Body{}, err
	}
	sigEnd := headerLen + c.SigLen
	return Body{
		Version: raw[0],
		Number:  number,
		Sig:     append([]byte(nil), raw[headerLen:sigEnd]...),
		PrevSig: append([]byte(nil), raw[sigEnd:]...),
	}, nil
}

// CheckNumber returns an error unless a record body of chain c can hold round n.
// The range is 1 to chain.MaxRound. Round 0 must never reach an upstream, because public/0 returns the latest round.
// Round 1 of a chain with a previous signature is an exception. Its previous signature is the 32-byte genesis seed.
func CheckNumber(c chain.Chain, n uint64) error {
	if n < 1 || n > chain.MaxRound {
		return fmt.Errorf("record: round %d is outside 1 to %d", n, uint64(chain.MaxRound))
	}
	if n == 1 && c.PrevSigLen > 0 {
		return fmt.Errorf("record: no record can hold round 1 of %s", c.BeaconID)
	}
	return nil
}
