// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package uot100

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

// fakeBus は書いた命令を覚え、読み出しには regs の値を返す。
type fakeBus struct {
	writes [][]byte
	regs   map[[2]byte]byte
	last   []byte
}

func (b *fakeBus) Bulk(ep uint8, data []byte, _ uint32) (int, error) {
	if ep == epOut {
		b.writes = append(b.writes, append([]byte(nil), data...))
		b.last = data
		return len(data), nil
	}
	if b.last == nil || b.last[0] != 0x01 {
		return 0, fmt.Errorf("読み出しの命令の前に読んだ")
	}
	resp := []byte{0x48, 0x75, 0x09, 0x15, 0x58, 0x01, 0x01, b.regs[[2]byte{b.last[1], b.last[2]}], 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	return copy(data, resp), nil
}

func newCtrl(regs map[[2]byte]byte) (*Ctrl, *fakeBus) {
	b := &fakeBus{regs: regs}
	return &Ctrl{Bus: b, Sleep: func(time.Duration) {}}, b
}

func TestPLL(t *testing.T) {
	// 19ch: 実機の調べの値 84=1f 85=8c 86=92 87=a4 88=0d
	if got, want := PLL(509.142857+0.5), [5]byte{0x1f, 0x8c, 0x92, 0xa4, 0x0d}; got != want {
		t.Errorf("19ch: % x, want % x", got, want)
	}
	// 13ch: 初期化の表の 1d 8c 9c a4 09 と小数部の下位がわずかに違う（アプリの周波数の丸めの差、0.2 kHz 程度）
	got := PLL(473.142857 + 0.5)
	if got[0] != 0x1d || got[1] != 0x8c || got[3] != 0xa4 || got[4] != 0x09 {
		t.Errorf("13ch: % x", got)
	}
	// 520 MHz を超えると帯のコードが 0x94
	if got := PLL(707.142857 + 0.5); got[1]&0xfc != 0x94 {
		t.Errorf("47ch: % x", got)
	}
}

func TestInitCalibration(t *testing.T) {
	c, b := newCtrl(map[[2]byte]byte{{1, 0x7f}: 0xb0, {1, 0x68}: 0x77})
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	// 実機で送ったのと同じ: 7f=70 → 7f=b0 → 74=70
	var cal [][]byte
	for _, w := range b.writes[70:] {
		if w[0] == 0x00 && w[1] == devTuner {
			cal = append(cal, w)
		}
	}
	want := [][]byte{{0, 1, 0x7f, 0x70, 0}, {0, 1, 0x7f, 0xb0, 0}, {0, 1, 0x74, 0x70, 0}}
	if len(cal) != 3 {
		t.Fatalf("調整の書き込み %d 個", len(cal))
	}
	for i := range want {
		if !bytes.Equal(cal[i], want[i]) {
			t.Errorf("調整 %d: % x, want % x", i, cal[i], want[i])
		}
	}
	lastW := b.writes[len(b.writes)-1]
	if !bytes.Equal(lastW, []byte{0, 0, 0x01, 0x02, 0}) {
		t.Errorf("最後は装置 0 の 01=02: % x", lastW)
	}
}

func TestTune19(t *testing.T) {
	c, b := newCtrl(map[[2]byte]byte{{1, 0x70}: 0x91, {1, 0x69}: 0x89})
	if err := c.Tune(509142857); err != nil {
		t.Fatal(err)
	}
	got := map[byte]byte{}
	for _, w := range b.writes {
		if w[0] == 0x00 && w[1] == devTuner {
			got[w[2]] = w[3]
		}
	}
	for reg, val := range map[byte]byte{0x75: 0x8b, 0x82: 0x30, 0x84: 0x1f, 0x85: 0x8c, 0x86: 0x92, 0x87: 0xa4, 0x88: 0x0d, 0x78: 0x83} {
		if got[reg] != val {
			t.Errorf("reg %#02x = %#02x, want %#02x", reg, got[reg], val)
		}
	}
}

func TestTuneVCOStep(t *testing.T) {
	// reg 0x70 の上位 4 ビットが 4 未満なら 1 つ下の行に移る
	c, b := newCtrl(map[[2]byte]byte{{1, 0x70}: 0x20, {1, 0x69}: 0x01})
	if err := c.Tune(509142857); err != nil {
		t.Fatal(err)
	}
	var vco []byte
	for _, w := range b.writes {
		if w[0] == 0x00 && w[1] == devTuner && w[2] == 0x75 {
			vco = append(vco, w[3])
		}
	}
	// 最初は周波数ごとの 6 組の 0x89、そのあと 0x8b から下がっていき、表の最初の行（0x87）で止まる
	if len(vco) < 3 || vco[0] != 0x89 || vco[1] != 0x8b || vco[2] != 0x8a || vco[len(vco)-1] != 0x87 {
		t.Errorf("0x75 の並び % x", vco)
	}
}

func TestTuneRange(t *testing.T) {
	c, _ := newCtrl(nil)
	if err := c.Tune(200000000); err == nil {
		t.Error("VHF を選べてしまう")
	}
	for ch := 13; ch <= 62; ch++ {
		if _, ok := vcoIndex(473.142857 + float64(ch-13)*6 + 0.5); !ok {
			t.Errorf("%dch に合う VCO の行が無い", ch)
		}
	}
}
