// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package cli

import (
	"bytes"
	"io"
	"testing"
)

func TestParseArgs(t *testing.T) {
	o, err := parseArgs("reconeseg", []string{"--pid", "0x0,0x1fc8", "27", "-", "out.ts"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.channel != 27 || o.seconds != 0 || o.output != "out.ts" || len(o.pids) != 2 || o.pids[1] != 0x1fc8 || o.index != -1 {
		t.Fatalf("%+v", o)
	}
	o, err = parseArgs("reconeseg", []string{"13", "30", "-"}, io.Discard)
	if err != nil || o.seconds != 30 || len(o.pids) != 1 || o.pids[0] != allPIDs {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range [][]string{
		{"12", "10", "-"},
		{"63", "10", "-"},
		{"27", "0", "-"},
		{"27", "10"},
		{"--pid", "0x3000", "27", "10", "-"},
		{"--device", "/dev/bus/usb/001/002", "--index", "0", "27", "10", "-"},
	} {
		if _, err := parseArgs("reconeseg", bad, io.Discard); err == nil {
			t.Errorf("%v で失敗しない", bad)
		}
	}
}

func TestFrequency(t *testing.T) {
	if f := frequency(13); f != 473142857 {
		t.Fatalf("13ch %d", f)
	}
	if f := frequency(27); f != 557142857 {
		t.Fatalf("27ch %d", f)
	}
}

func packet(n byte) []byte {
	p := make([]byte, packetSize)
	p[0] = 0x47
	p[3] = n
	return p
}

func TestAligner(t *testing.T) {
	var stream []byte
	stream = append(stream, 1, 2, 3) // ゴミ
	for i := range 4 {
		stream = append(stream, packet(byte(i))...)
	}
	a := &aligner{}
	var out []byte
	// 半端な長さで切って渡す
	for len(stream) > 0 {
		n := min(100, len(stream))
		out = append(out, a.feed(stream[:n])...)
		stream = stream[n:]
	}
	// 最後のパケットは次の受信まで持っておく
	if a.skipped != 3 || len(out) != 3*packetSize {
		t.Fatalf("skipped %d, %d バイト", a.skipped, len(out))
	}
	out = append(out, a.feed(packet(4))...)
	for i := range 4 {
		if !bytes.Equal(out[i*packetSize:(i+1)*packetSize], packet(byte(i))) {
			t.Fatalf("%d 個目が違う", i)
		}
	}
}

func TestAlignerMidGap(t *testing.T) {
	// 2 個目のパケットの途中が 50 バイト欠けた
	var stream []byte
	stream = append(stream, packet(0)...)
	stream = append(stream, packet(1)[:100]...)
	for i := 2; i < 5; i++ {
		stream = append(stream, packet(byte(i))...)
	}
	a := &aligner{}
	out := a.feed(stream)
	if len(out) != 3*packetSize {
		t.Fatalf("%d バイト（3 パケットのはず。最後は持っておく）", len(out))
	}
	for i := 0; i < len(out); i += packetSize {
		if out[i] != 0x47 {
			t.Fatalf("%d バイト目が同期バイトでない", i)
		}
	}
	if out[packetSize+3] != 2 {
		t.Fatalf("欠けたパケットのあとが 2 番でない: %d", out[packetSize+3])
	}
}
