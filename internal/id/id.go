// Package id generates sortable identifiers used across the control plane.
// IDs are 26-character Crockford base32 ULIDs: a 48-bit millisecond timestamp
// followed by 80 bits of randomness. They sort by creation time as text, which
// keeps cursor pagination simple and portable to PostgreSQL.
package id

import (
	"crypto/rand"
	"fmt"
	"time"
)

// New returns a new ULID.
func New() string {
	var ms uint64 = uint64(time.Now().UnixMilli())
	var b [16]byte
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	if _, err := rand.Read(b[6:]); err != nil {
		panic(fmt.Sprintf("ulid: cannot read randomness: %v", err))
	}
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var out [26]byte
	var bitBuf uint32
	var bits int
	var oi int
	for _, v := range b {
		bitBuf = (bitBuf << 8) | uint32(v)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out[oi] = alphabet[(bitBuf>>bits)&0x1F]
			oi++
		}
	}
	if bits > 0 {
		out[oi] = alphabet[(bitBuf<<(5-bits))&0x1F]
	}
	return string(out[:])
}
