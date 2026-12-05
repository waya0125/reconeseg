// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package iodata

import (
	"bytes"
	"testing"
)

func TestDeriveAuthResponseSC400(t *testing.T) {
	chal := []byte{0xe7, 0x59, 0x50, 0xd7}
	wantAuth := [8]byte{0x15, 0xb0, 0xb6, 0x81, 0x77, 0x48, 0x53, 0xcd}
	wantResp := [8]byte{0x7c, 0x23, 0x42, 0x5b, 0xc1, 0xd2, 0x83, 0x2a}

	auth, resp := DeriveAuthResponseBytes(chal, false, DefaultSessionStdKey)
	if auth != wantAuth {
		t.Fatalf("auth = %x, want %x", auth, wantAuth)
	}
	if resp != wantResp {
		t.Fatalf("resp = %x, want %x", resp, wantResp)
	}
}

func TestDeriveAuthResponseSC200Endian(t *testing.T) {
	idBE := []byte{0xb2, 0xbf, 0x4c, 0x5d}
	idLE := []byte{0x5d, 0x4c, 0xbf, 0xb2}

	authBE, respBE := DeriveAuthResponseBytes(idBE, true, DefaultSessionStdKey)
	authLE, respLE := DeriveAuthResponseBytes(idLE, false, DefaultSessionStdKey)
	if authBE != authLE || respBE != respLE {
		t.Fatalf("BE/LE mismatch: (%x,%x) vs (%x,%x)", authBE, respBE, authLE, respLE)
	}
}

func TestDecryptTSPacketSC400(t *testing.T) {
	key := [8]byte{0x53, 0x77, 0xad, 0x59, 0xac, 0xd4, 0x71, 0xf0}
	blk, err := NewSessionCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 188)
	copy(raw[0:4], []byte{0x10, 0xff, 0x1f, 0x47})
	ctBlk := []byte{0x74, 0x4e, 0x53, 0x30, 0x69, 0x66, 0x58, 0x72}
	for off := 4; off < 188; off += 8 {
		copy(raw[off:off+8], ctBlk)
	}
	dec := make([]byte, 188)
	DecryptTSPacket(dec, raw, blk, true)
	if !bytes.Equal(dec[0:4], []byte{0x47, 0x1f, 0xff, 0x10}) {
		t.Fatalf("header = %x", dec[0:4])
	}
	for i := 4; i < 188; i++ {
		if dec[i] != 0xff {
			t.Fatalf("byte %d = %#x, want 0xff", i, dec[i])
		}
	}
}

func TestDecryptTSPacketSC200RoundTrip(t *testing.T) {
	blk, err := NewSessionCipher(DefaultSessionStdKey)
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 188)
	copy(plain[0:4], []byte{0x47, 0x1f, 0xff, 0x10})
	for i := 4; i < 188; i++ {
		plain[i] = byte(i)
	}
	enc := make([]byte, 188)
	copy(enc[0:4], plain[0:4])
	var ct [8]byte
	for off := 4; off < 188; off += 8 {
		blk.Encrypt(ct[:], plain[off:off+8])
		copy(enc[off:off+4], ct[4:8])
		copy(enc[off+4:off+8], ct[0:4])
	}
	dec := make([]byte, 188)
	DecryptTSPacket(dec, enc, blk, false)
	if !bytes.Equal(dec, plain) {
		t.Fatalf("round-trip mismatch")
	}
}
