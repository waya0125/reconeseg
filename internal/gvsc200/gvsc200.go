// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package gvsc200 は I-O DATA GV-SC200（04bb:051d）を usbfs で動かす。
//
// 手順は Windows のアプリと GVSC200.sys の調べから起こした。
// 2026-11-28 時点で、初期化と選局の書き込みは実機で通り、チューナーの AGC（reg 0x36）は動くが、
// 復調のロック（reg 0x32）と TS の受信はまだ確かめられていない。
//
// 付属アプリは初期化の前に、機器と暗号の鍵を交換している（USBIDReq：命令 0x50 で 4 バイトを受ける →
// ExEncKey：鍵を作る → SendKey：命令 0x51 で 8 バイトを送る）。これは機器の保護の仕組みなので、
// reconeseg では実装しない。そのため reconeseg からは GV-SC200 を使えないようにしている（このパッケージは調査の記録として残す）。
package gvsc200

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/waya0125/reconeseg/internal/usbfs"
)

const (
	epCmd   = 0x01 // 命令
	epReply = 0x82 // 読み出しの返事（1 バイト）
	epTS    = 0x84 // TS

	addrDemod = 0x77
	addrTuner = 0x60

	// アプリは 3008 バイト（188×16）ずつ読んでいる
	tsChunk = 3008
	tsURBs  = 16

	timeoutMS = 1000
)

// RegLock は復調の状態、RegLevel は受信の強さ（AGC）。
const (
	RegLock  = 0x32
	RegLevel = 0x36
)

// demodInit は復調の初期化の 26 組（レジスタ, 値）。55 バイトの 1 回の書き込みで送る。
var demodInit = [][2]byte{
	{0x04, 0x08}, {0x05, 0x01}, {0x06, 0x70}, {0x08, 0x2d}, {0x09, 0x12}, {0x14, 0x22},
	{0x15, 0xf8}, {0x19, 0xbb}, {0x40, 0x0f}, {0x43, 0xf8}, {0x47, 0x58}, {0x4d, 0x0c},
	{0xa1, 0x40}, {0xa5, 0x4c}, {0xac, 0x01}, {0xad, 0x80}, {0xae, 0x43}, {0xaf, 0x03},
	{0xb0, 0x22}, {0xb9, 0xd9}, {0xbd, 0xe9}, {0xbe, 0xe0}, {0xc0, 0x1c}, {0xc4, 0x20},
	{0xc5, 0x04}, {0xca, 0x33},
}

// tunerInit はチューナーの reg 0〜7 の初期値（reg 6・7 は 13ch の分周）。
var tunerInit = []byte{0x10, 0x01, 0xd9, 0x17, 0x09, 0x38, 0x33, 0xd0}

// Bus は機器とのバルク転送（試験では偽物に替える）。
type Bus interface {
	Bulk(endpoint uint8, data []byte, timeoutMS uint32) (int, error)
}

// Ctrl は命令のやり取りだけを受け持つ（TS は扱わない）。
type Ctrl struct {
	Bus   Bus
	Sleep func(time.Duration)
}

func (c *Ctrl) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (c *Ctrl) write(cmd []byte) error {
	n, err := c.Bus.Bulk(epCmd, cmd, timeoutMS)
	if err != nil {
		return err
	}
	if n != len(cmd) {
		return fmt.Errorf("gvsc200: 命令 % x が %d バイトしか送れない", cmd, n)
	}
	return nil
}

// WriteDemod は復調のレジスタに書く: 12 77 02 RR VV。
func (c *Ctrl) WriteDemod(reg, val byte) error {
	return c.write([]byte{0x12, addrDemod, 0x02, reg, val})
}

// WriteTuner は復調を通してチューナーのレジスタに書く: 13 77 60 04 02 01 RR VV。
func (c *Ctrl) WriteTuner(reg, val byte) error {
	return c.write([]byte{0x13, addrDemod, addrTuner, 0x04, 0x02, 0x01, reg, val})
}

// ReadDemod は復調のレジスタを読む: 10 77 01 RR を送り、1 バイト受ける。
func (c *Ctrl) ReadDemod(reg byte) (byte, error) {
	if err := c.write([]byte{0x10, addrDemod, 0x01, reg}); err != nil {
		return 0, err
	}
	buf := make([]byte, 64)
	n, err := c.Bus.Bulk(epReply, buf, timeoutMS)
	if err != nil {
		return 0, err
	}
	if n < 1 {
		return 0, fmt.Errorf("gvsc200: reg %#02x の返事が空", reg)
	}
	return buf[0], nil
}

// Init は復調とチューナーを初期化する（アプリの 0x549670 と同じ並び）。
func (c *Ctrl) Init() error {
	if err := c.WriteDemod(0x01, 0x01); err != nil {
		return err
	}
	if err := c.WriteDemod(0x02, 0x02); err != nil {
		return err
	}
	block := []byte{0x12, addrDemod, byte(len(demodInit) * 2)}
	for _, p := range demodInit {
		block = append(block, p[0], p[1])
	}
	if err := c.write(block); err != nil {
		return err
	}
	if err := c.WriteDemod(0x01, 0x02); err != nil {
		return err
	}
	c.sleep(2 * time.Millisecond)
	for reg, val := range tunerInit {
		if err := c.WriteTuner(byte(reg), val); err != nil {
			return err
		}
	}
	return nil
}

// Divider はチャンネルの分周の値（チューナーの reg 6・7）。13ch が 13264、1ch ごとに 168。
func Divider(ch int) uint16 {
	return uint16(13264 + 168*(ch-13))
}

// Tune は UHF のチャンネルを選ぶ。
func (c *Ctrl) Tune(ch int) error {
	if ch < 13 || ch > 62 {
		return fmt.Errorf("gvsc200: チャンネル %d は選べない（13〜62）", ch)
	}
	n := Divider(ch)
	if err := c.WriteTuner(0x06, byte(n>>8)); err != nil {
		return err
	}
	if err := c.WriteTuner(0x07, byte(n)); err != nil {
		return err
	}
	c.sleep(10 * time.Millisecond)
	return c.WriteDemod(0x01, 0x02)
}

// Locked は reg 0x32 の値が復調のロックを表すか。
// アプリ（OneSegPc.exe の 0x549230）は 0x0a を「受信」（1）、3〜9 を途中の段階（0x0d〜0x13）、それ以外を「未受信」（2）としている。
// UOT-100（同じ系統の復調）と同じく 0x0a がロック。
func Locked(v byte) bool { return v == 0x0a }

// Device は開いた GV-SC200。
type Device struct {
	Ctrl
	USB    *usbfs.Device
	stream *usbfs.Stream
	log    io.Writer
}

// Open は機器を開いて初期化する。TS は StartTS で受け始める。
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
	for _, ep := range []uint8{epCmd, epReply, epTS} {
		_ = u.ClearHalt(ep)
	}
	d := &Device{Ctrl: Ctrl{Bus: u}, USB: u, log: log}
	if err := d.Init(); err != nil {
		u.Close()
		return nil, fmt.Errorf("%s: 初期化できない: %w", path, err)
	}
	return d, nil
}

// StartTS は TS の受信を始める（専用の開始の命令は無く、EP4 IN を読み続けるだけ）。
func (d *Device) StartTS() error {
	if d.stream != nil {
		return nil
	}
	s, err := d.USB.StartStream(epTS, tsURBs, tsChunk, 1024)
	if err != nil {
		return err
	}
	d.stream = s
	return nil
}

// TS は受けた TS を流す。StartTS の前は nil。
func (d *Device) TS() <-chan []byte {
	if d.stream == nil {
		return nil
	}
	return d.stream.Chunks
}

// Close は受信を止めて閉じる。
func (d *Device) Close() error {
	var errs []error
	if d.stream != nil {
		d.stream.Stop()
		if d.stream.Dropped > 0 || d.stream.Errors > 0 {
			fmt.Fprintf(d.log, "USB: dropped %d chunks, %d failed transfers (last: %v)\n",
				d.stream.Dropped, d.stream.Errors, d.stream.LastError)
		}
	}
	errs = append(errs, d.USB.Close())
	return errors.Join(errs...)
}
