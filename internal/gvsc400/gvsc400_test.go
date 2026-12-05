// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package gvsc400

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/waya0125/reconeseg/internal/iodata"
)

type fakeBotBus struct {
	cbws     [][]byte
	inQueue  [][]byte
	lastTag  uint32
}

func (b *fakeBotBus) Bulk(ep uint8, data []byte, _ uint32) (int, error) {
	if ep == epOut {
		cp := append([]byte(nil), data...)
		b.cbws = append(b.cbws, cp)
		b.lastTag = binary.LittleEndian.Uint32(cp[4:8])
		sub := cp[16]
		switch sub {
		case 0x00:
			b.inQueue = append(b.inQueue, []byte("GVSC400 "))
		case 0x50:
			b.inQueue = append(b.inQueue, []byte{0xe7, 0x59, 0x50, 0xd7})
		case 0x01:
			b.inQueue = append(b.inQueue, []byte{0x0a, 0x00})
		case 0x02:
			b.inQueue = append(b.inQueue, []byte{0x88, 0x00})
		case 0x03:
			b.inQueue = append(b.inQueue, make([]byte, 8))
		}
		var csw [13]byte
		copy(csw[0:4], "USBS")
		binary.LittleEndian.PutUint32(csw[4:8], b.lastTag)
		b.inQueue = append(b.inQueue, csw[:])
		return len(data), nil
	}
	if len(b.inQueue) == 0 {
		return 0, nil
	}
	pkt := b.inQueue[0]
	b.inQueue = b.inQueue[1:]
	return copy(data, pkt), nil
}

func (b *fakeBotBus) ClearHalt(uint8) error { return nil }
func (b *fakeBotBus) Reset() error          { return nil }

func TestAuthenticateAndTune(t *testing.T) {
	b := &fakeBotBus{}
	c := &Ctrl{Bus: b, Sleep: func(time.Duration) {}}

	blk, err := c.Authenticate(iodata.DefaultSessionStdKey)
	if err != nil || blk == nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	// Expect: 0x00, 0x50, 0x27, 0x21, 0x22, 0x20
	wantSubs := []byte{0x00, 0x50, 0x27, 0x21, 0x22, 0x20}
	if len(b.cbws) != len(wantSubs) {
		t.Fatalf("cbws = %d, want %d", len(b.cbws), len(wantSubs))
	}
	for i, s := range wantSubs {
		if b.cbws[i][16] != s {
			t.Errorf("cbw[%d] sub=%#02x, want %#02x", i, b.cbws[i][16], s)
		}
	}
	wantResp := []byte{0x7c, 0x23, 0x42, 0x5b, 0xc1, 0xd2, 0x83, 0x2a}
	if !bytes.Equal(b.cbws[2][19:27], wantResp) {
		t.Errorf("0x27 resp = %x, want %x", b.cbws[2][19:27], wantResp)
	}

	if err := c.Tune(27); err != nil {
		t.Fatalf("Tune failed: %v", err)
	}
	sig, err := c.GetSignal()
	if err != nil {
		t.Fatalf("GetSignal failed: %v", err)
	}
	if !sig.Locked() || sig.Level != 0x88 {
		t.Fatalf("sig = %+v", sig)
	}
}
