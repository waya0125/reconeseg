// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package gvsc200

import (
	"bytes"
	"testing"
	"time"
)

type fakeBus struct {
	writes [][]byte
	reply  byte
}

func (b *fakeBus) Bulk(ep uint8, data []byte, _ uint32) (int, error) {
	if ep == epCmd {
		b.writes = append(b.writes, append([]byte(nil), data...))
		return len(data), nil
	}
	data[0] = b.reply
	return 1, nil
}

func TestInit(t *testing.T) {
	b := &fakeBus{}
	c := &Ctrl{Bus: b, Sleep: func(time.Duration) {}}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	if len(b.writes) != 12 {
		t.Fatalf("書き込み %d 回（12 回のはず）", len(b.writes))
	}
	block := b.writes[2]
	if len(block) != 55 || !bytes.Equal(block[:5], []byte{0x12, 0x77, 0x34, 0x04, 0x08}) || block[54] != 0x33 {
		t.Errorf("26 組の書き込み: % x", block)
	}
	if !bytes.Equal(b.writes[11], []byte{0x13, 0x77, 0x60, 0x04, 0x02, 0x01, 0x07, 0xd0}) {
		t.Errorf("最後: % x", b.writes[11])
	}
}

func TestTune(t *testing.T) {
	b := &fakeBus{}
	c := &Ctrl{Bus: b, Sleep: func(time.Duration) {}}
	if err := c.Tune(19); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		{0x13, 0x77, 0x60, 0x04, 0x02, 0x01, 0x06, 0x37},
		{0x13, 0x77, 0x60, 0x04, 0x02, 0x01, 0x07, 0xc0},
		{0x12, 0x77, 0x02, 0x01, 0x02},
	}
	for i := range want {
		if !bytes.Equal(b.writes[i], want[i]) {
			t.Errorf("%d: % x, want % x", i, b.writes[i], want[i])
		}
	}
	if Divider(13) != uint16(tunerInit[6])<<8|uint16(tunerInit[7]) {
		t.Error("13ch の分周が初期値と合わない")
	}
}

func TestReadDemod(t *testing.T) {
	b := &fakeBus{reply: 0xa7}
	c := &Ctrl{Bus: b}
	v, err := c.ReadDemod(RegLevel)
	if err != nil || v != 0xa7 {
		t.Fatalf("%#x %v", v, err)
	}
	if !bytes.Equal(b.writes[0], []byte{0x10, 0x77, 0x01, 0x36}) {
		t.Errorf("% x", b.writes[0])
	}
}

func TestLocked(t *testing.T) {
	for v := 0; v < 256; v++ {
		if Locked(byte(v)) != (v == 0x0a) {
			t.Errorf("Locked(%#02x)", v)
		}
	}
}
