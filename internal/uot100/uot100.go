// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package uot100 はヒロ・コーポレーション UOT-100（SEAGRAND 10c4:2030）を usbfs で動かす。
//
// 機器は SiLabs C8051F + USBXpress。命令は EP2 OUT に 5 バイト、返事と TS は EP2 IN（0x82）に来る。
// 手順は Windows のアプリと SIUSBXP.sys の調べから起こした。
// 2026-11-28 時点で、初期化・選局の書き込みと PLL のロックは実機で通ったが、
// 復調のロック（装置 0 の reg 0x32 = 0x0a）と TS の受信はまだ確かめられていない。
// 付属アプリ（uot_100.exe）の制御は、初期化・選局・状態の読み出し・開始・停止のほかに無く、鍵の交換などの保護も見当たらない。
package uot100

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/waya0125/reconeseg/internal/usbfs"
)

const (
	epOut = 0x02
	epIn  = 0x82

	devDemod = 0x00 // 装置 0: 復調
	devTuner = 0x01 // 装置 1: チューナー

	// アプリは 197 バイトずつ読んでいる
	tsChunk = 197
	tsURBs  = 64

	timeoutMS = 1000
)

// RegLock は装置 0 の復調の状態。LockValue ならロック。
const (
	RegLock   = 0x32
	LockValue = 0x0a
)

// tunerInit は装置 1 の初期化の 70 組（5 ms おきに書く）。
var tunerInit = [][2]byte{
	{0x73, 0x00}, {0x74, 0x70}, {0x75, 0x89}, {0x76, 0xc3}, {0x77, 0x12}, {0x78, 0x83}, {0x79, 0x00},
	{0x7a, 0x20}, {0x7b, 0x00}, {0x7c, 0x27}, {0x7d, 0x14}, {0x7e, 0x04}, {0x7f, 0xb0}, {0x80, 0x00},
	{0x81, 0x93}, {0x82, 0x30}, {0x83, 0x09}, {0x84, 0x1d}, {0x85, 0x8c}, {0x86, 0x9c}, {0x87, 0xa4},
	{0x88, 0x09}, {0x89, 0xff}, {0x8a, 0xb2}, {0x8b, 0x94}, {0x8c, 0xce}, {0x8d, 0x55}, {0x8e, 0x3a},
	{0x8f, 0x7f}, {0x90, 0x81}, {0x91, 0x7f}, {0x92, 0x81}, {0x93, 0x01}, {0x94, 0xc6}, {0x95, 0x72},
	{0x96, 0x46}, {0x97, 0x7e}, {0x98, 0x13}, {0x99, 0x00}, {0x9a, 0x00}, {0x9b, 0x00}, {0x9c, 0x00},
	{0x9d, 0x00}, {0x9e, 0xe0}, {0x9f, 0x7f}, {0xa0, 0x04}, {0xa1, 0xb0}, {0xa2, 0x7e}, {0xa3, 0x7f},
	{0xa4, 0x02}, {0xa5, 0x1f}, {0xa6, 0x1f}, {0xa7, 0x1f}, {0xa8, 0x1f}, {0xa9, 0x1f}, {0xaa, 0x1f},
	{0xab, 0x1f}, {0xac, 0x1f}, {0xad, 0x1f}, {0xae, 0x1f}, {0xaf, 0x1f}, {0xb0, 0x1f}, {0xb1, 0x1f},
	{0xb2, 0x1f}, {0xb3, 0x1f}, {0xb4, 0x1f}, {0xb5, 0x21}, {0xb6, 0x02}, {0xa2, 0x00}, {0xa3, 0x48},
}

// demodInit は装置 0 の初期化の 24 組（5 ms おきに書く）。GV-SC200 の復調の表とほぼ同じ。
var demodInit = [][2]byte{
	{0x01, 0x01}, {0x05, 0x01}, {0x06, 0x70}, {0x4d, 0x0e}, {0x70, 0x01}, {0x40, 0x0f}, {0x43, 0xf8},
	{0x47, 0xc0}, {0xa1, 0x40}, {0xa5, 0x4c}, {0xb9, 0xd9}, {0xac, 0x01}, {0xad, 0x80}, {0xae, 0x43},
	{0xaf, 0x01}, {0xb0, 0x22}, {0xbd, 0xe9}, {0xc0, 0x1c}, {0xc4, 0x20}, {0xc5, 0x04}, {0xca, 0x33},
	{0x08, 0x0c}, {0x09, 0x12}, {0x01, 0x02},
}

// vcoRow は VCO の表の 1 行。LO が lo 以上 hi 未満なら使う（MHz）。
type vcoRow struct {
	lo, hi float64
	b0, b1 byte
}

// vcoTable は UHF に関わる行（アプリの表の 7〜30 行目）。添字 0 がアプリの 7 行目。
var vcoTable = []vcoRow{
	{458, 470, 0, 0x7}, {470, 475, 0, 0x8}, {475, 487, 0, 0x9}, {487, 505, 0, 0xa},
	{505, 518, 0, 0xb}, {518, 530, 0, 0xc}, {530, 548, 0, 0xd}, {548, 560, 0, 0xe},
	{560, 570, 0, 0xf}, {570, 585, 1, 0x6}, {585, 595, 1, 0x7}, {595, 608, 1, 0x8},
	{608, 620, 1, 0x9}, {620, 638, 1, 0xa}, {638, 650, 1, 0xb}, {650, 668, 1, 0xc},
	{668, 686, 1, 0xd}, {686, 698, 1, 0xe}, {698, 710, 1, 0xf}, {710, 728, 2, 0x6},
	{728, 746, 2, 0x7}, {746, 758, 2, 0x8}, {758, 767, 2, 0x9}, {767, 787, 2, 0xa},
}

func vcoIndex(lo float64) (int, bool) {
	for i, r := range vcoTable {
		if lo >= r.lo && lo < r.hi {
			return i, true
		}
	}
	return 0, false
}

// bandExtra は周波数ごとに装置 1 に書く 6 組（チャンネル中心の MHz で分ける）。
func bandExtra(centerMHz float64) [][2]byte {
	switch {
	case centerMHz < 548:
		return [][2]byte{{0x75, 0x89}, {0x78, 0x83}, {0x79, 0x00}, {0x7a, 0x20}, {0x7b, 0x00}, {0x7d, 0x14}}
	case centerMHz < 662:
		return [][2]byte{{0x75, 0x8a}, {0x78, 0x8f}, {0x79, 0x03}, {0x7a, 0x21}, {0x7b, 0x02}, {0x7d, 0x1c}}
	default:
		return [][2]byte{{0x75, 0x89}, {0x78, 0x8f}, {0x79, 0x03}, {0x7a, 0x8b}, {0x7b, 0x86}, {0x7d, 0x9c}}
	}
}

// PLL は LO（MHz、UHF なので RF と同じ）から reg 0x84〜0x88 の値を出す。基準は 16 MHz、小数部は 20 ビット。
func PLL(loMHz float64) [5]byte {
	n := loMHz / 16
	ni := uint32(n)
	f := uint32(math.Round((n - float64(ni)) * (1 << 20)))
	if f >= 1<<20 {
		ni++
		f -= 1 << 20
	}
	code := byte(0x94)
	if loMHz < 520 {
		code = 0x8c
	}
	return [5]byte{byte(ni), code | byte((ni>>8)&3), byte(f), byte(f >> 8), byte(f>>16) & 0x0f}
}

// Bus は機器との転送（試験では偽物に替える）。
type Bus interface {
	Bulk(endpoint uint8, data []byte, timeoutMS uint32) (int, error)
}

// flusher は USBXpress の溜まりを捨てられる Bus（usbfs の機器）。
type flusher interface {
	Control(requestType, request uint8, value, index uint16, data []byte, timeoutMS uint32) (int, error)
}

// flush は USBXpress の送受信の溜まりを捨てる（ベンダー要求 0x02、wValue 1。アプリの SI_FlushBuffers に当たる）。
func (c *Ctrl) flush() {
	if f, ok := c.Bus.(flusher); ok {
		_, _ = f.Control(0x40, 0x02, 0x0001, 0, nil, timeoutMS)
	}
}

// Ctrl は命令のやり取りだけを受け持つ（TS の受信が始まる前に使う）。
type Ctrl struct {
	Bus   Bus
	Sleep func(time.Duration)
	Log   io.Writer
}

func (c *Ctrl) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (c *Ctrl) send(cmd []byte) error {
	n, err := c.Bus.Bulk(epOut, cmd, timeoutMS)
	if err != nil {
		return err
	}
	if n != len(cmd) {
		return fmt.Errorf("uot100: 命令 % x が %d バイトしか送れない", cmd, n)
	}
	return nil
}

// Write は装置 dev のレジスタに書く: 00 DD RR VV 00。
func (c *Ctrl) Write(dev, reg, val byte) error {
	return c.send([]byte{0x00, dev, reg, val, 0x00})
}

func (c *Ctrl) writeAll(dev byte, pairs [][2]byte, gap time.Duration) error {
	for _, p := range pairs {
		if err := c.Write(dev, p[0], p[1]); err != nil {
			return err
		}
		c.sleep(gap)
	}
	return nil
}

// Read は装置 dev のレジスタを読む: 01 DD RR ff ff を送り、50 ms 後に 20 バイトの返事を受ける（値は 8 バイト目）。
func (c *Ctrl) Read(dev, reg byte) (byte, error) {
	if err := c.send([]byte{0x01, dev, reg, 0xff, 0xff}); err != nil {
		return 0, err
	}
	c.sleep(50 * time.Millisecond)
	buf := make([]byte, 64)
	n, err := c.Bus.Bulk(epIn, buf, timeoutMS)
	// アプリは読むたびに SI_FlushBuffers で送受信の溜まりを捨てている
	c.flush()
	if err != nil {
		return 0, err
	}
	if n < 8 {
		return 0, fmt.Errorf("uot100: 装置 %d の reg %#02x の返事が短い（%d バイト: % x）", dev, reg, n, buf[:n])
	}
	return buf[7], nil
}

// Init は装置 1 の 70 組 → 調整 → 装置 0 の 24 組の順に初期化する。
func (c *Ctrl) Init() error {
	if err := c.writeAll(devTuner, tunerInit, 5*time.Millisecond); err != nil {
		return err
	}
	// 調整（アプリの 0x427a20）
	v, err := c.Read(devTuner, 0x7f)
	if err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x7f, (v&0x3f)|0x40); err != nil {
		return err
	}
	c.sleep(time.Millisecond)
	r, err := c.Read(devTuner, 0x68)
	if err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x7f, (v&0x3f)|0x80); err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x74, (r>>4)<<4); err != nil {
		return err
	}
	return c.writeAll(devDemod, demodInit, 5*time.Millisecond)
}

func (c *Ctrl) setVCO(i int, lo float64) error {
	row := vcoTable[i]
	const band = 3 // UHF（RF 400〜880 MHz）、LO は RF の 1 倍
	if err := c.Write(devTuner, 0x75, row.b1|0x80); err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x82, ((row.b0<<2)|band)<<4); err != nil {
		return err
	}
	p := PLL(lo)
	for k, v := range p {
		if err := c.Write(devTuner, byte(0x84+k), v); err != nil {
			return err
		}
	}
	if err := c.Write(devTuner, 0x83, 0x0b); err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x83, 0x09); err != nil {
		return err
	}
	c.sleep(time.Millisecond)
	return nil
}

// Tune は中心周波数 hz（UHF）を選ぶ。復調のロックは待たない（Locked で見る）。
func (c *Ctrl) Tune(hz uint32) error {
	center := float64(hz) / 1e6
	lo := center + 0.5 // アプリは中心から 0.5 MHz ずらして選ぶ
	if lo < 400 || lo >= 787 {
		return fmt.Errorf("uot100: %.3f MHz は選べない（UHF の 13〜62ch だけ）", center)
	}
	c.flush()
	// 周波数ごとの 6 組。VCO の reg 0x75 はこのあと上書きする（アプリでの前後は未確認）
	if err := c.writeAll(devTuner, bandExtra(center), 5*time.Millisecond); err != nil {
		return err
	}
	if err := c.Write(devTuner, 0x78, 0x83); err != nil {
		return err
	}
	i, ok := vcoIndex(lo)
	if !ok {
		return fmt.Errorf("uot100: %.3f MHz に合う VCO の行が無い", lo)
	}
	// VCO の追い込み（最大 15 回）
	for try := 0; try < 15; try++ {
		if err := c.setVCO(i, lo); err != nil {
			return err
		}
		v, err := c.Read(devTuner, 0x70)
		if err != nil {
			return err
		}
		t := v >> 4
		if t < 4 && i > 0 {
			i--
		} else if t > 12 && i < len(vcoTable)-1 {
			i++
		} else {
			break
		}
	}
	// PLL のロック待ち（reg 0x69 の bit0）
	for try := 0; try < 20; try++ {
		v, err := c.Read(devTuner, 0x69)
		if err != nil {
			return err
		}
		if v&1 != 0 {
			break
		}
		c.sleep(time.Millisecond)
	}
	return c.Write(devDemod, 0x01, 0x02)
}

// Status は装置 0 の reg 0x32（復調の状態）を読む。
func (c *Ctrl) Status() (byte, error) { return c.Read(devDemod, RegLock) }

// Device は開いた UOT-100。
type Device struct {
	Ctrl
	USB    *usbfs.Device
	stream *usbfs.Stream
	ts     chan []byte
	pumped chan struct{}
	log    io.Writer

	// StatusChunks は TS に混ざる状態の報告（"BER" を含む塊）の数
	StatusChunks int
}

// Open は機器を開き、USBXpress を有効にして初期化する。
func Open(path string, log io.Writer) (*Device, error) {
	u, err := usbfs.Open(path)
	if err != nil {
		return nil, err
	}
	if err := u.DisconnectDriver(0); err != nil {
		fmt.Fprintln(log, err)
	}
	if err := u.Claim(0); err != nil {
		u.Close()
		return nil, err
	}
	// USBXpress の有効化（ベンダー要求 0x02、wValue 2）。これが無いと返事が来ない
	if _, err := u.Control(0x40, 0x02, 0x0002, 0, nil, timeoutMS); err != nil {
		u.Close()
		return nil, fmt.Errorf("%s: USBXpress を有効にできない: %w", path, err)
	}
	_ = u.ClearHalt(epOut)
	_ = u.ClearHalt(epIn)
	d := &Device{Ctrl: Ctrl{Bus: u, Log: log}, USB: u, log: log}
	if err := d.Init(); err != nil {
		u.Close()
		return nil, fmt.Errorf("%s: 初期化できない: %w", path, err)
	}
	return d, nil
}

// StartTS は開始の命令（02 00 00 00 00）を送って TS を受け始める。これ以降は Read を使えない。
func (d *Device) StartTS() error {
	if d.stream != nil {
		return nil
	}
	if err := d.send([]byte{0x02, 0, 0, 0, 0}); err != nil {
		return err
	}
	d.sleep(time.Millisecond)
	s, err := d.USB.StartStream(epIn, tsURBs, tsChunk, 4096)
	if err != nil {
		return err
	}
	d.stream = s
	d.ts = make(chan []byte, 4096)
	d.pumped = make(chan struct{})
	go d.pump()
	return nil
}

var berMark = []byte("BER")

func (d *Device) pump() {
	defer close(d.pumped)
	defer close(d.ts)
	for chunk := range d.stream.Chunks {
		if len(chunk) > 0 && chunk[0] != 0x47 && bytes.Contains(chunk, berMark) {
			d.StatusChunks++
			continue
		}
		d.ts <- chunk
	}
}

// TS は受けた TS を流す。StartTS の前は nil。
func (d *Device) TS() <-chan []byte { return d.ts }

// Close は止めて閉じる。
func (d *Device) Close() error {
	var errs []error
	if d.stream != nil {
		_ = d.send([]byte{0x03, 0, 0, 0, 0})
		d.stream.Stop()
		<-d.pumped
		if d.stream.Dropped > 0 || d.stream.Errors > 0 {
			fmt.Fprintf(d.log, "USB: dropped %d chunks, %d failed transfers (last: %v)\n",
				d.stream.Dropped, d.stream.Errors, d.stream.LastError)
		}
	}
	errs = append(errs, d.USB.Close())
	return errors.Join(errs...)
}
